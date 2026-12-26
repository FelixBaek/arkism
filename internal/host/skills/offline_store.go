package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"

	"github.com/FelixBaek/arkism/internal/host"
)

// The offline cache is one SQLite file per server, token and scope under the
// host state directory. It holds what GET /v1/sync/pull answered (active
// memories, approved skills), the pull cursor, and the writes queued while the
// server was unreachable. It is a cache and a queue, never a replica: the
// server stays the only authority and every queued write goes through its
// normal checks when it is pushed.
var offlineSyncDir = host.Env("ARKISM_SYNC_STATE", filepath.Join(host.AgentsState, "sync"))

const offlineSchema = `
CREATE TABLE IF NOT EXISTS memories (id TEXT PRIMARY KEY, body TEXT NOT NULL, search TEXT NOT NULL, updated_at TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS skills (skill_id TEXT PRIMARY KEY, body TEXT NOT NULL, search TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sync_cursor (name TEXT PRIMARY KEY, cursor TEXT NOT NULL, scope TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS pending_mutations (seq INTEGER PRIMARY KEY AUTOINCREMENT, mutation_id TEXT NOT NULL UNIQUE,
 kind TEXT NOT NULL, token_file TEXT NOT NULL, payload TEXT NOT NULL, base_revision INTEGER, created_at TEXT NOT NULL,
 state TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS queue_target (name TEXT PRIMARY KEY, base_url TEXT NOT NULL, scope TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS space_tools (name TEXT PRIMARY KEY, lists TEXT NOT NULL, updated_at TEXT NOT NULL);`

type offlineDB struct {
	conn  *sqlite.Conn
	path  string
	base  string         // the server this cache belongs to
	scope map[string]any // and the scope
}

// offlineCachePath names the cache of this router's server, token and scope; the
// token is only hashed, so a cache never mixes what two principals may read.
func offlineCachePath() (string, error) {
	tok, err := readToken(routerTokenFile)
	if err != nil {
		return "", err
	}
	return offlinePathOf(routerBaseURL, tok, host.Scope())
}

func offlinePathOf(base, tok string, scope map[string]any) (string, error) {
	key, err := host.Dumps([]any{strings.TrimRight(base, "/"), digest([]byte(tok)), scope}, host.DumpOpts{SortKeys: true})
	if err != nil {
		return "", err
	}
	return filepath.Join(offlineSyncDir, digest([]byte(key))[:32]+".db"), nil
}

// openOfflineDB opens the cache; with create false a missing file is os.ErrNotExist.
func openOfflineDB(create bool) (*offlineDB, error) {
	path, err := offlineCachePath()
	if err != nil {
		return nil, err
	}
	if !create {
		if _, err := os.Stat(path); err != nil {
			return nil, err
		}
	} else if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := openOfflineFile(path)
	if err == nil {
		db.base, db.scope = routerBaseURL, host.Scope()
	}
	return db, err
}

// openOfflineFile opens any cache file of this computer; its server and scope are not known yet (queueTarget).
func openOfflineFile(path string) (*offlineDB, error) {
	conn, err := sqlite.Open(path)
	if err != nil {
		return nil, err
	}
	db := &offlineDB{conn: conn, path: path}
	if err = conn.BusyTimeout(5 * time.Second); err == nil {
		err = conn.Exec(offlineSchema)
	}
	if err != nil {
		db.close()
		return nil, err
	}
	return db, nil
}

func (d *offlineDB) close() { _ = d.conn.Close() }

func bindAll(stmt *sqlite.Stmt, args []any) error {
	for i, a := range args {
		var err error
		switch v := a.(type) {
		case nil:
			err = stmt.BindNull(i + 1)
		case string:
			err = stmt.BindText(i+1, v)
		case int:
			err = stmt.BindInt64(i+1, int64(v))
		case int64:
			err = stmt.BindInt64(i+1, v)
		default:
			err = fmt.Errorf("offline cache: cannot bind %T", a)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (d *offlineDB) exec(query string, args ...any) error {
	stmt, _, err := d.conn.Prepare(query)
	if err != nil {
		return err
	}
	defer stmt.Close()
	if err := bindAll(stmt, args); err != nil {
		return err
	}
	return stmt.Exec()
}

func (d *offlineDB) each(query string, args []any, fn func(*sqlite.Stmt) error) error {
	stmt, _, err := d.conn.Prepare(query)
	if err != nil {
		return err
	}
	defer stmt.Close()
	if err := bindAll(stmt, args); err != nil {
		return err
	}
	for stmt.Step() {
		if err := fn(stmt); err != nil {
			return err
		}
	}
	return stmt.Err()
}

// tx runs fn in one write transaction; nothing of it is kept when fn fails.
func (d *offlineDB) tx(fn func() error) error {
	if err := d.conn.Exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if err := fn(); err != nil {
		_ = d.conn.Exec("ROLLBACK")
		return err
	}
	return d.conn.Exec("COMMIT")
}

const offlineCursorName = "pull"

// cursor is the stored pull cursor; "" before the first complete page.
func (d *offlineDB) cursor() (string, error) {
	cursor := ""
	err := d.each(`SELECT cursor FROM sync_cursor WHERE name=?`, []any{offlineCursorName}, func(s *sqlite.Stmt) error {
		cursor = s.ColumnText(0)
		return nil
	})
	return cursor, err
}

func (d *offlineDB) setCursor(cursor string) error {
	scope, err := host.Dumps(host.Scope(), host.DumpOpts{SortKeys: true})
	if err != nil {
		return err
	}
	return d.exec(`INSERT INTO sync_cursor (name,cursor,scope,updated_at) VALUES (?,?,?,?)
ON CONFLICT(name) DO UPDATE SET cursor=excluded.cursor, scope=excluded.scope, updated_at=excluded.updated_at`,
		offlineCursorName, cursor, scope, isoMillis(time.Now()))
}

// offlineMutation is one queued write.
type offlineMutation struct {
	Seq          int64
	MutationID   string
	Kind         string
	TokenFile    string
	Payload      string
	BaseRevision *int64
}

func (d *offlineDB) enqueue(m offlineMutation) error {
	var base any
	if m.BaseRevision != nil {
		base = *m.BaseRevision
	}
	if err := d.writeQueueTarget(); err != nil {
		return err
	}
	return d.exec(`INSERT INTO pending_mutations (mutation_id,kind,token_file,payload,base_revision,created_at) VALUES (?,?,?,?,?,?)`,
		m.MutationID, m.Kind, m.TokenFile, m.Payload, base, isoMillis(time.Now()))
}

// writeQueueTarget keeps where the queue goes, for one that finds it under other settings (adoptOldQueues, pushOtherQueues).
func (d *offlineDB) writeQueueTarget() error {
	scope, err := host.Dumps(d.scope, host.DumpOpts{SortKeys: true})
	if err != nil {
		return err
	}
	return d.exec(`INSERT INTO queue_target (name,base_url,scope) VALUES ('push',?,?)
ON CONFLICT(name) DO UPDATE SET base_url=excluded.base_url, scope=excluded.scope`, d.base, scope)
}

// readQueueTarget takes the server and scope the queued writes were made for; false when none is known.
func (d *offlineDB) readQueueTarget() (bool, error) {
	err := d.each(`SELECT base_url, scope FROM queue_target WHERE name='push'`, nil, func(s *sqlite.Stmt) error {
		scope, err := host.Loads(s.ColumnText(1))
		d.base, d.scope = s.ColumnText(0), asMap(scope)
		return err
	})
	return d.base != "" && d.scope != nil, err
}

// queuedWithOurToken says the queue was made with the very token this process has, so it is for the same server even
// when the address changed since.
func (d *offlineDB) queuedWithOurToken() bool {
	tok, err := readToken(routerTokenFile)
	if err != nil {
		return false
	}
	path, err := offlinePathOf(d.base, tok, d.scope)
	return err == nil && path == d.path
}

// takeQueue moves the writes of another queue file to the end of this one: all of them, or only those that name one
// of this router's token files.
func (d *offlineDB) takeQueue(path string, all bool) error {
	if err := d.exec(`ATTACH DATABASE ? AS old`, path); err != nil {
		return err
	}
	which := []any{0, routerTokenFile, agentTokenFile}
	if all {
		which[0] = 1
	}
	return d.tx(func() error {
		if err := d.exec(`INSERT OR IGNORE INTO pending_mutations (mutation_id,kind,token_file,payload,base_revision,created_at,state,attempts,last_error)
 SELECT mutation_id,kind,token_file,payload,base_revision,created_at,state,attempts,last_error FROM old.pending_mutations WHERE ?=1 OR token_file IN (?,?) ORDER BY seq`, which...); err != nil {
			return err
		}
		return d.exec(`DELETE FROM old.pending_mutations WHERE ?=1 OR token_file IN (?,?)`, which...)
	})
}

// rejectedWrite is a queued write the server refused for good; its text is never shown.
type rejectedWrite struct{ mutationID, kind, queuedAt, reason string }

func (d *offlineDB) rejected() ([]rejectedWrite, error) {
	var out []rejectedWrite
	err := d.each(`SELECT mutation_id,kind,created_at,last_error FROM pending_mutations WHERE state='rejected' ORDER BY seq`, nil, func(s *sqlite.Stmt) error {
		out = append(out, rejectedWrite{s.ColumnText(0), s.ColumnText(1), s.ColumnText(2), s.ColumnText(3)})
		return nil
	})
	return out, err
}

func (d *offlineDB) clearRejected() error {
	return d.exec(`DELETE FROM pending_mutations WHERE state='rejected'`)
}

// pending lists the queued writes still to push, oldest first.
func (d *offlineDB) pending() ([]offlineMutation, error) {
	var out []offlineMutation
	err := d.each(`SELECT seq,mutation_id,kind,token_file,payload,base_revision FROM pending_mutations WHERE state='pending' ORDER BY seq`, nil, func(s *sqlite.Stmt) error {
		m := offlineMutation{Seq: s.ColumnInt64(0), MutationID: s.ColumnText(1), Kind: s.ColumnText(2), TokenFile: s.ColumnText(3), Payload: s.ColumnText(4)}
		if s.ColumnType(5) != sqlite.NULL {
			v := s.ColumnInt64(5)
			m.BaseRevision = &v
		}
		out = append(out, m)
		return nil
	})
	return out, err
}

func (d *offlineDB) countPending() (int, error) {
	n := 0
	err := d.each(`SELECT count(*) FROM pending_mutations WHERE state='pending'`, nil, func(s *sqlite.Stmt) error {
		n = s.ColumnInt(0)
		return nil
	})
	return n, err
}

// saveQueued says a save_work of this checkpoint still waits; before, when set, counts only those queued earlier.
func (d *offlineDB) saveQueued(id string, before int64) (bool, error) {
	n := 0
	err := d.each(`SELECT count(*) FROM pending_mutations WHERE state='pending' AND kind='save_work' AND (?=0 OR seq<?) AND json_extract(payload,'$.id')=?`,
		[]any{before, before, id}, func(s *sqlite.Stmt) error {
			n = s.ColumnInt(0)
			return nil
		})
	return n > 0, err
}

// offlineState is what this cache holds; syncedAt is "" before the first pull. queueError is why the oldest write
// that was tried still waits: a short code.
type offlineState struct {
	memories, skills, queued, rejected int
	syncedAt, queueError               string
}

const oldestQueueError = `(SELECT last_error FROM pending_mutations WHERE state='pending' AND last_error<>'' ORDER BY seq LIMIT 1)`

func (d *offlineDB) state() (offlineState, error) {
	var out offlineState
	err := d.each(`SELECT (SELECT count(*) FROM memories), (SELECT count(*) FROM skills),
 (SELECT count(*) FROM pending_mutations WHERE state='pending'), (SELECT count(*) FROM pending_mutations WHERE state='rejected'),
 (SELECT updated_at FROM sync_cursor WHERE name=?), `+oldestQueueError, []any{offlineCursorName}, func(s *sqlite.Stmt) error {
		out = offlineState{memories: s.ColumnInt(0), skills: s.ColumnInt(1), queued: s.ColumnInt(2), rejected: s.ColumnInt(3), syncedAt: s.ColumnText(4), queueError: s.ColumnText(5)}
		return nil
	})
	return out, err
}

// settle removes a write the server answered for good; a rejection is kept
// apart (state rejected) so the person can see what was refused.
func (d *offlineDB) settle(mutationID, status, reason string) error {
	if status == "rejected" {
		return d.exec(`UPDATE pending_mutations SET state='rejected', last_error=?, attempts=attempts+1 WHERE mutation_id=?`, reason, mutationID)
	}
	return d.exec(`DELETE FROM pending_mutations WHERE mutation_id=?`, mutationID)
}

func (d *offlineDB) retryLater(mutationID, reason string) error {
	return d.exec(`UPDATE pending_mutations SET attempts=attempts+1, last_error=? WHERE mutation_id=?`, reason, mutationID)
}

func offlineSearchText(parts ...any) string {
	var b strings.Builder
	for _, p := range parts {
		switch v := p.(type) {
		case string:
			b.WriteString(v)
		case []any:
			for _, x := range v {
				b.WriteString(" " + pyStr(x))
			}
		}
		b.WriteString("\n")
	}
	return strings.ToLower(b.String())
}

func (d *offlineDB) putMemory(m map[string]any) error {
	body, err := host.Dumps(m, host.DumpOpts{NoASCII: true})
	if err != nil {
		return err
	}
	id := str(m["id"])
	if id == "" {
		return errors.New("offline cache: memory without id")
	}
	search := offlineSearchText(m["text"], m["summary"], m["keywords"], m["tags"], m["kind"])
	return d.exec(`INSERT INTO memories (id,body,search,updated_at) VALUES (?,?,?,?)
ON CONFLICT(id) DO UPDATE SET body=excluded.body, search=excluded.search, updated_at=excluded.updated_at`, id, body, search, str(m["updated_at"]))
}

func (d *offlineDB) putSkill(item map[string]any) error {
	body, err := host.Dumps(item, host.DumpOpts{NoASCII: true})
	if err != nil {
		return err
	}
	id := str(item["skill_id"])
	if id == "" {
		return errors.New("offline cache: skill without skill_id")
	}
	search := offlineSearchText(item["name"], item["description"], item["tags"], item["category"], id)
	return d.exec(`INSERT INTO skills (skill_id,body,search) VALUES (?,?,?)
ON CONFLICT(skill_id) DO UPDATE SET body=excluded.body, search=excluded.search`, id, body, search)
}

// offlineRow is one cached record with the lowercased text it is matched on.
type offlineRow struct {
	body   map[string]any
	search string
}

func (d *offlineDB) rows(table string) ([]offlineRow, error) {
	query := map[string]string{"memories": `SELECT body,search FROM memories ORDER BY updated_at DESC, id`, "skills": `SELECT body,search FROM skills ORDER BY skill_id`}[table]
	var out []offlineRow
	err := d.each(query, nil, func(s *sqlite.Stmt) error {
		v, err := host.Loads(s.ColumnText(0))
		if err != nil {
			return err
		}
		out = append(out, offlineRow{body: asMap(v), search: s.ColumnText(1)})
		return nil
	})
	return out, err
}

// purge drops every cached record (a non-cacheable space, or arkism sync --reset);
// the write queue is kept.
func (d *offlineDB) purge() error {
	return d.tx(func() error {
		for _, q := range []string{`DELETE FROM memories`, `DELETE FROM skills`, `DELETE FROM sync_cursor`} {
			if err := d.exec(q); err != nil {
				return err
			}
		}
		return nil
	})
}
