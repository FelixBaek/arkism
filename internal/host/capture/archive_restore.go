package capture

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// Bringing back the conversation of a memory (contract): the server names expired conversations that an active
// memory still cites (POST /v1/session-archives/lost), only of the device labels this computer collects. This
// computer looks for the agent's own log at the very place it was collected from: the archive id is made of
// device, agent, session and path, and the log must still say it is that session. Only the text the server had
// comes back: the log, or its beginning, with the very hash the server names. What the log has since, such as
// words typed while capture was paused, stays here. The text then takes the normal upload, with the same
// capture settings, private spans and secret handling. The server never names a session a person deleted, and
// refuses it again when the text arrives.

const (
	archiveLostPages  = 25    // answers one run asks for
	archiveLostPeriod = 86400 // seconds between two looks of the hourly job
	archiveLostMark   = "lost_checked_at"
	archiveLostCursor = "lost_cursor" // where the next run goes on in a list too long for one
)

type archiveLost struct {
	id, sid, device, origin, sha256 string
	exact                           bool // a memory names a message of this very log
}

// lostArchives asks which conversations are wanted, from where the last run ended, and where the next one
// goes on ("" at the beginning). A server that does not know the question, or does not let this token ask it,
// wants none.
func (c *collector) lostArchives(devices []string) ([]archiveLost, string, error) {
	var out []archiveLost
	last, _ := c.state.Get(archiveLostCursor)
	after := sstr(last)
	for range archiveLostPages {
		payload := map[string]any{"devices": devices}
		if after != "" {
			payload["after"] = after
		}
		reply, err := c.client.post("lost", payload)
		var api *APIError
		if errors.As(err, &api) && (api.Status == 400 || api.Status == 403 || api.Status == 404 || api.Status == 405) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", err
		}
		items, _ := reply["items"].([]any)
		for _, item := range items {
			m := obj(item)
			lost := archiveLost{id: sstr(m["id"]), sid: sstr(m["session_id"]), device: sstr(m["device"]), origin: sstr(m["origin"]), sha256: sstr(m["sha256"]), exact: m["message_cited"] == true}
			if evidenceHash.MatchString(lost.id) && evidenceHash.MatchString(lost.sha256) && lost.sid != "" && slices.Contains(devices, lost.device) {
				out = append(out, lost)
			}
		}
		if after = sstr(reply["next_cursor"]); after == "" {
			break
		}
	}
	return out, after, nil
}

// restoreLost uploads again the wanted conversations whose logs are still here.
func (c *collector) restoreLost() error {
	if c.archiveCaptureSkipped() {
		return nil
	}
	var roots []archiveRoot
	var devices []string
	for _, r := range archiveRoots() {
		if exists(r.root) {
			roots, devices = append(roots, r), append(devices, r.device)
		}
	}
	zcode, pcZcode := filepath.Join(host.Home, ".zcode/cli/db/db.sqlite"), filepath.Join(archivePC, "zcode-sessions")
	if exists(zcode) {
		devices = append(devices, "server")
	}
	if exists(pcZcode) {
		devices = append(devices, "pc")
	}
	slices.Sort(devices)
	if devices = slices.Compact(devices); len(devices) == 0 {
		return nil
	}
	lost, next, err := c.lostArchives(devices)
	if err != nil {
		return err
	}
	c.state.Set(archiveLostCursor, next)
	c.restore = map[string]archiveLost{}
	for _, l := range lost {
		c.restore[l.id] = l
	}
	for _, r := range roots {
		c.restoreRoot(r, lost)
	}
	for _, l := range lost {
		if l.origin != "zcode" || l.id != archiveIdentity(l.device, "zcode", l.sid, "db-session") {
			continue
		}
		switch path := filepath.Join(pcZcode, sha256Hex([]byte(l.sid))+".jsonl"); {
		case l.device == "pc" && isFile(path):
			c.attempt(path, func() error { return c.zcodeExport(path) })
		case l.device == "server" && isFile(zcode):
			c.attempt(zcode+" "+l.sid, func() error { return c.restoreZcode(zcode, l.sid) })
		}
	}
	return nil
}

// restoreRoot finds the wanted logs below one folder. The archive id tells the file without opening any other.
func (c *collector) restoreRoot(r archiveRoot, lost []archiveLost) {
	var here []archiveLost
	for _, l := range lost {
		if l.device == r.device && l.origin == r.origin {
			here = append(here, l)
		}
	}
	if len(here) == 0 {
		return
	}
	for _, path := range globAll(r.root, r.glob) {
		rel, err := filepath.Rel(r.root, path)
		if err != nil || !isFile(path) {
			continue
		}
		for _, l := range here {
			logical := rel
			if l.id != archiveIdentity(l.device, l.origin, l.sid, rel) {
				if logical = filepath.ToSlash(rel); l.id != archiveIdentity(l.device, l.origin, l.sid, logical) {
					continue
				}
			}
			if !l.exact && helperLog(path, l.origin, logical) {
				c.counts.inc("helper_skipped")
				break
			}
			// The session is read from the log again: a file that is another session now has another id
			// and is not taken.
			c.attempt(path, func() error { return c.file(path, r.device, r.origin, logical, "", -1) })
			break
		}
	}
}

func (c *collector) restoreZcode(path, sid string) error {
	if c.archiveCaptureSkipped(path) {
		return nil
	}
	resolved, err := filepath.EvalSymlinks(absPath(path))
	if err != nil {
		return err
	}
	err = zcodeSnapshot(resolved, sid, func(target string, observed float64, revision any) error {
		return c.upload(target, "server", "zcode", sid, "db-session", observed, "reconstructed_zcode", revision, resolved)
	})
	var missing zcodeMissing
	if errors.As(err, &missing) {
		return nil // the agent does not have it any more
	}
	return err
}

// restoreDaily is the hourly job's look for lost conversations, once a day. It never fails the job.
func (c *collector) restoreDaily() {
	last, _ := c.state.Get(archiveLostMark)
	if at, ok := num(last); ok && at <= timeNow() && timeNow()-at < archiveLostPeriod {
		return
	}
	r := newCollector(c.client, c.state, true)
	r.stderr = c.stderr
	if err := r.restoreLost(); err != nil {
		r.say("restore: " + strings.TrimSpace(err.Error()))
		if !errors.Is(err, os.ErrNotExist) {
			return // asked again next hour
		}
	}
	if n := r.counts.n["committed"]; n > 0 {
		c.counts.add("restored", n)
	}
	c.state.Set(archiveLostMark, timeNow())
}

// errArchiveLogChanged: a wanted log does not hold the text the server had any more. It stays where it is.
const errArchiveLogChanged = valueErr("log_changed")

// keepLostText cuts the snapshot of a wanted log to the text the server had: all of it, or its beginning up to
// the end of a line; cut says it was not all of it.
func keepLostText(snapshot, format, sum string) (cut bool, err error) {
	f, err := os.Open(snapshot)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	digest, size := sha256.New(), int64(0)
	add := func(part []byte) bool {
		digest.Write(part) // a hash never fails to write
		size += int64(len(part))
		return hexSum(digest) == sum
	}
	if format == "sqlite_snapshot" { // a database has no lines
		if _, err = io.Copy(digest, f); err == nil && hexSum(digest) != sum {
			err = errArchiveLogChanged
		}
		return false, err
	}
	found := false
	for r := bufio.NewReaderSize(f, 1<<16); !found; {
		line, err := r.ReadSlice('\n')
		end := len(line)
		if end > 0 && line[end-1] == '\n' {
			end-- // it may have been read before its newline was written
		}
		switch found = add(line[:end]) || end < len(line) && add(line[end:]); {
		case found, err == nil, errors.Is(err, bufio.ErrBufferFull):
		case errors.Is(err, io.EOF):
			return false, errArchiveLogChanged
		default:
			return false, err
		}
	}
	if size == info.Size() {
		return false, nil
	}
	return true, os.Truncate(snapshot, size)
}

func hexSum(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }
