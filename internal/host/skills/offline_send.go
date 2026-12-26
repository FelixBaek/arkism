package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"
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
	db, err := openOfflineDB(false)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	defer db.close()
	if n, err := db.countPending(); err == nil && n == 0 {
		return false
	}
	_ = pushOffline(ctx, db, &offlineSyncReport{}) // what failed stays queued
	n, err := db.countPending()
	return err != nil || n > 0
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
			failed = append(failed, pushQueueFile(ctx, path, rep))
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
	return pushOffline(ctx, db, rep)
}

// showRejected lists the writes the server refused, without their text, and forgets them when clear is set.
func showRejected(w io.Writer, clear bool) error {
	n := 0
	for _, path := range offlineFiles() {
		db, err := openOfflineFile(path)
		if err != nil {
			return err
		}
		refused, err := db.rejected()
		if err == nil && clear {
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
	case n > 0 && clear:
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
