package skills

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/processlock"
)

// offlineRetryWaits are the waits between two tries to send the queue; the last one repeats.
var offlineRetryWaits = []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

// offlineSender sends the queued writes of a stdio router in the background: right after the start, then with
// growing waits while something is left, and at once when a call reached the server. With an empty queue it only waits
// to be told.
type offlineSender struct {
	queued, online chan struct{}
}

// offlineSend is the sender of this process; nil, and then silent, outside a stdio router.
var offlineSend *offlineSender

// startOfflineSender runs a sender until stop. stop breaks off a request on its way (its ids make a second
// send safe) and never holds up the end of the process for more than a second.
func startOfflineSender() (*offlineSender, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	s, done := &offlineSender{queued: make(chan struct{}, 1), online: make(chan struct{}, 1)}, make(chan struct{})
	go func() {
		defer close(done)
		s.run(ctx)
	}()
	return s, func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}
}

// noteQueued says a write was just queued.
func (s *offlineSender) noteQueued() {
	if s != nil {
		poke(s.queued)
	}
}

// noteOnline says a call just reached the server.
func (s *offlineSender) noteOnline() {
	if s != nil {
		poke(s.online)
	}
}

func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default: // told already
	}
}

func (s *offlineSender) run(ctx context.Context) {
	tries := 0
	var again <-chan time.Time
	wait := func() { again = time.After(offlineRetryWaits[min(tries, len(offlineRetryWaits)-1)]) }
	for {
		if again = nil; sendOfflineQueue(ctx) {
			wait()
		}
	told:
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.queued: // the server just failed to take it: the first wait begins, unless it already runs
				if again == nil || tries > 0 {
					tries = 0
					wait()
				}
			case <-s.online:
				break told
			case <-again:
				tries++
				break told
			}
		}
	}
}

// sendOfflineQueue tries the queue once and reports whether something is left to send.
func sendOfflineQueue(ctx context.Context) bool {
	busy := adoptOldQueues()
	db, err := openOfflineDB(false)
	if err != nil {
		return busy || !errors.Is(err, os.ErrNotExist)
	}
	defer db.close()
	if n, err := db.countPending(); err == nil && n == 0 {
		return busy
	}
	_ = pushOffline(ctx, db, &offlineSyncReport{}) // what failed stays queued with its reason
	n, err := db.countPending()
	return busy || err != nil || n > 0
}

var (
	offlineAdoptMu sync.Mutex
	offlineAdopted string // the queue the old ones were moved into
)

// adoptOldQueues moves into this router's queue what was queued for the same server and scope before a setting
// changed: the address (the desktop app takes another port when its own is taken) or the token inside the same token
// file. Another agent's queue is left to that agent, whose token says who wrote. True when a queue was in use and has
// to be looked at again.
func adoptOldQueues() (busy bool) {
	own, err := offlineCachePath()
	if err != nil {
		return false
	}
	offlineAdoptMu.Lock()
	defer offlineAdoptMu.Unlock()
	if offlineAdopted == own {
		return false
	}
	for _, path := range offlineFiles() {
		if path != own && adoptQueue(path) {
			busy = true
		}
	}
	if !busy {
		offlineAdopted = own
	}
	return busy
}

func adoptQueue(path string) (busy bool) {
	old, err := openOfflineFile(path)
	if err != nil {
		return false // arkism sync names a queue that cannot be read
	}
	defer old.close()
	state, err := old.state()
	if err != nil || state.queued+state.rejected == 0 {
		return false
	}
	if known, err := old.readQueueTarget(); err != nil || !known || !maps.Equal(old.scope, host.Scope()) {
		return false
	}
	sameToken := old.queuedWithOurToken()
	if !sameToken && strings.TrimRight(old.base, "/") != strings.TrimRight(routerBaseURL, "/") {
		return false
	}
	unlock, err := processlock.Acquire(path + ".push")
	if err != nil {
		return true
	}
	defer unlock()
	own, err := openOfflineDB(true)
	if err != nil {
		return true
	}
	defer own.close()
	if err := own.writeQueueTarget(); err != nil {
		return true
	}
	return own.takeQueue(path, sameToken) != nil
}

func offlineFiles() []string {
	paths, _ := filepath.Glob(filepath.Join(offlineSyncDir, "*.db"))
	return paths
}

// pushOtherQueues sends what agents queued under another server, token or scope than this command has: an agent's
// settings can name its own (ARKISM_AGENT, the address of the PC app).
func pushOtherQueues(ctx context.Context, rep *offlineSyncReport) error {
	own, _ := offlineCachePath()
	var failed []error
	for _, path := range offlineFiles() {
		if path != own {
			if err := pushQueueFile(ctx, path, rep); err != nil {
				failed = append(failed, fmt.Errorf("%s: %w", path, err))
			}
		}
	}
	return errors.Join(failed...)
}

func pushQueueFile(ctx context.Context, path string, rep *offlineSyncReport) error {
	db, err := openOfflineFile(path)
	if err != nil {
		return err
	}
	defer db.close()
	n, err := db.countPending()
	if err != nil || n == 0 {
		return err
	}
	if known, err := db.readQueueTarget(); err != nil {
		return err
	} else if !known {
		return fmt.Errorf("%d writes were queued by an older arkism with other settings; start the agent that queued them once", n)
	}
	if db.queuedWithOurToken() {
		db.base = routerBaseURL
	} else if own := strings.TrimRight(routerBaseURL, "/"); strings.TrimRight(db.base, "/") != own && loopback(db.base) {
		// Whatever listens there now would get the token and the text.
		return fmt.Errorf("%d writes are for an Arkism at %s on this computer, not the one this command uses (%s); start the agent that queued them, or set ARKISM_URL and ARKISM_TOKEN_FILE as it has them", n, db.base, own)
	}
	return pushOffline(ctx, db, rep)
}

func loopback(base string) bool {
	u, err := url.Parse(base)
	return err == nil && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

// showRejected lists the writes the server refused, without their text, and forgets them when forget is set.
func showRejected(w io.Writer, forget bool) error {
	n := 0
	for _, path := range offlineFiles() {
		db, err := openOfflineFile(path)
		if err != nil {
			return err
		}
		refused, err := db.rejected()
		if err == nil && forget {
			err = db.clearRejected()
		}
		db.close()
		if err != nil {
			return err
		}
		for _, r := range refused {
			fmt.Fprintf(w, "  rejected %s %s %s: %s\n", r.queuedAt, r.kind, r.mutationID, r.reason)
		}
		n += len(refused)
	}
	switch {
	case n > 0 && forget:
		fmt.Fprintf(w, "forgot %d rejected writes\n", n)
	case n > 0:
		fmt.Fprintf(w, "%d rejected writes are not sent again; arkism sync --clear-rejected forgets them\n", n)
	}
	return nil
}

// OfflineWrites counts what agents of this computer wrote that is not on a server.
type OfflineWrites struct {
	Queued, Rejected             int
	OldestQueued, OldestRejected time.Time
	Error                        string // why the oldest one that was tried still waits: a short code
}

// CountOfflineWrites reads every queue of this computer without changing one (arkism doctor).
func CountOfflineWrites() (OfflineWrites, error) {
	var out OfflineWrites
	for _, path := range offlineFiles() {
		conn, err := sqlite.OpenFlags(path, sqlite.OPEN_READONLY)
		if err != nil {
			return out, err
		}
		db := &offlineDB{conn: conn, path: path}
		if err = conn.BusyTimeout(5 * time.Second); err == nil {
			err = db.countWrites(&out)
		}
		db.close()
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (d *offlineDB) countWrites(out *OfflineWrites) error {
	err := d.each(`SELECT `+oldestQueueError, nil, func(s *sqlite.Stmt) error {
		out.Error = cmp.Or(out.Error, s.ColumnText(0))
		return nil
	})
	if err != nil {
		return err
	}
	return d.each(`SELECT state, count(*), min(created_at) FROM pending_mutations GROUP BY state`, nil, func(s *sqlite.Stmt) error {
		n, oldest := &out.Queued, &out.OldestQueued
		if s.ColumnText(0) == "rejected" {
			n, oldest = &out.Rejected, &out.OldestRejected
		}
		*n += s.ColumnInt(1)
		at, err := time.Parse(time.RFC3339, s.ColumnText(2))
		if oldest.IsZero() || at.Before(*oldest) {
			*oldest = at
		}
		return err
	})
}
