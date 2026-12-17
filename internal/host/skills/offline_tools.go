package skills

import (
	"encoding/json"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"
)

// The space's MCP tool allowlists are kept in the offline cache next to the
// records. A router started while the server cannot be reached has never read
// them, and without them it lists no tool, so the cache could only answer a
// session that began online. With the kept lists that router lists and runs
// the same tools as online; the cache then answers the reads and queues the
// writes. Only `arkism sync` adds the lists, after a pull the server marked
// cacheable; a router that reads them online refreshes a kept copy, and a pull
// of a space that may not be cached (an encrypted one) drops it.

const offlineToolListsKey = "lists"

// putSpaceTools keeps the lists the server answered.
func (d *offlineDB) putSpaceTools(lists spaceToolLists) error {
	raw, err := json.Marshal(lists)
	if err != nil {
		return err
	}
	return d.exec(`INSERT INTO space_tools (name, lists, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET lists=excluded.lists, updated_at=excluded.updated_at`,
		offlineToolListsKey, string(raw), time.Now().UTC().Format(time.RFC3339))
}

// refreshSpaceToolsRow replaces kept lists and never adds them.
func (d *offlineDB) refreshSpaceToolsRow(lists spaceToolLists) error {
	raw, err := json.Marshal(lists)
	if err != nil {
		return err
	}
	return d.exec(`UPDATE space_tools SET lists=?, updated_at=? WHERE name=?`, string(raw), time.Now().UTC().Format(time.RFC3339), offlineToolListsKey)
}

func (d *offlineDB) dropSpaceTools() error {
	return d.exec(`DELETE FROM space_tools`)
}

// spaceTools reads the kept lists; false when none are kept.
func (d *offlineDB) spaceTools() (spaceToolLists, bool, error) {
	var raw string
	found := false
	err := d.each(`SELECT lists FROM space_tools WHERE name=?`, []any{offlineToolListsKey}, func(s *sqlite.Stmt) error {
		raw, found = s.ColumnText(0), true
		return nil
	})
	if err != nil || !found {
		return spaceToolLists{}, false, err
	}
	var lists spaceToolLists
	if err = json.Unmarshal([]byte(raw), &lists); err != nil {
		return spaceToolLists{}, false, err
	}
	return lists, true, nil
}

// keepOfflineSpaceTools stores the space's lists after a pull: kept for a
// cacheable space, dropped for one that may not be cached. A failed read keeps
// what was there, since the pull itself succeeded.
func keepOfflineSpaceTools(db *offlineDB, cacheable bool) error {
	if !cacheable {
		return db.dropSpaceTools()
	}
	lists, err := spaceToolsFetch()
	if err != nil {
		return nil
	}
	return db.putSpaceTools(lists)
}

// refreshOfflineSpaceTools updates a kept copy with lists the router just read
// (best effort): the copy then matches the space's settings as of this session.
func refreshOfflineSpaceTools(lists spaceToolLists) {
	if !routerOffline {
		return
	}
	db, err := openOfflineDB(false)
	if err != nil {
		return
	}
	defer db.close()
	_ = db.refreshSpaceToolsRow(lists)
}

// offlineSpaceTools reads the kept lists for a router that could not reach the server.
func offlineSpaceTools() (spaceToolLists, bool) {
	if !routerOffline {
		return spaceToolLists{}, false
	}
	db, err := openOfflineDB(false)
	if err != nil {
		return spaceToolLists{}, false
	}
	defer db.close()
	lists, ok, err := db.spaceTools()
	return lists, ok && err == nil
}
