package capture

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
)

// archiveAbout is what a session's own log says about it: the title its agent or person gave it, the folder
// it ran in and when it began, and whether it is the log of a helper the agent started in that session. A log
// that says nothing leaves it empty; nothing is made from the talk itself.
type archiveAbout struct {
	Title, Folder string
	Started       float64
	Helper        bool
}

// archiveAboutVersion goes up when this reads more from a log than before: a log of the collection window that
// was sent under another version is sent once more, so the server learns the rest.
const archiveAboutVersion = "1"

const archiveAboutLine = 256 << 10 // a title or folder record is short; a longer line is talk or a tool's output

func (a archiveAbout) addTo(payload map[string]any) {
	if a.Title != "" {
		payload["title"] = head(a.Title, 300)
	}
	if a.Folder != "" && len(a.Folder) <= 1024 {
		payload["folder"] = a.Folder
	}
	if a.Started > 0 {
		payload["started_at"] = archiveISO(a.Started)
	}
	if a.Helper {
		payload["helper"] = true
	}
}

// aboutMark stands for what a log of this session says about it, beyond the log's own bytes, which have a
// signature: the version, and for codex the title, which is kept in another file and can change later.
func (c *collector) aboutMark(origin, sid string) string {
	switch origin {
	case "claude_code", "zcode":
		return archiveAboutVersion
	case "codex":
		if c.codexTitles == nil {
			c.codexTitles = usageCodexTitles()
		}
		return archiveAboutVersion + ":" + sha256Hex([]byte(c.codexTitles[sid]))[:16]
	}
	return ""
}

// aboutRefused is the mark after a server refused these fields: an older one is asked again the next day.
func aboutRefused(now float64) string { return "refused:" + archiveISO(now)[:10] }

// helperLog: Claude Code writes the log of each helper to <session>/subagents/, before that beside the
// session's own, with the session's id in it and every record marked isSidechain.
func helperLog(path, origin, logical string) bool {
	if origin != "claude_code" {
		return false
	}
	if parts := strings.Split(strings.ReplaceAll(logical, `\`, "/"), "/"); slices.Contains(parts[:len(parts)-1], "subagents") {
		return true
	}
	helper, records := false, 0
	_ = eachJSONLine(path, func(line []byte) bool {
		if row, err := loadObjBytes(line); err == nil {
			if v, has := row["isSidechain"]; has {
				helper = v == true
				return false
			}
		}
		records++
		return records < 8
	})
	return helper
}

// readArchiveAbout reads it from a transcript snapshot; a file it cannot read says nothing.
func readArchiveAbout(snapshot, origin, sid string) archiveAbout {
	switch origin {
	case "claude_code":
		return claudeAbout(snapshot, sid)
	case "codex":
		a := logAbout(snapshot, func(row map[string]any) (any, any) {
			return obj(row["payload"])["cwd"], row["timestamp"]
		})
		a.Title = usageCodexTitles()[sid]
		return a
	case "zcode":
		return zcodeAbout(snapshot)
	}
	return archiveAbout{}
}

// logAbout takes the first folder and the first time of a log.
func logAbout(path string, read func(row map[string]any) (folder, at any)) archiveAbout {
	var a archiveAbout
	_ = eachJSONLine(path, func(line []byte) bool {
		if len(line) > archiveAboutLine {
			return true
		}
		if row, err := loadObjBytes(line); err == nil {
			folder, at := read(row)
			a.Folder = cmp.Or(a.Folder, sstr(folder))
			if a.Started == 0 {
				if ts, aware, ok := fromISO(sstr(at)); ok && aware {
					a.Started = ts
				}
			}
		}
		return a.Folder == "" || a.Started == 0
	})
	return a
}

// claudeAbout: a title the person gave (custom-title) goes before the agent's own name for the session, its
// automatic title and the summary of a compaction. A summary counts only when it closes this very log:
// Claude Code also writes summaries of other sessions into a new file.
func claudeAbout(path, sid string) archiveAbout {
	a := logAbout(path, func(row map[string]any) (any, any) { return row["cwd"], row["timestamp"] })
	titles := map[string]string{}
	leaf := ""
	_ = eachJSONLine(path, func(line []byte) bool {
		if len(line) > archiveAboutLine || !bytes.Contains(line, []byte(`-title"`)) && !bytes.Contains(line, []byte(`"agent-name"`)) && !bytes.Contains(line, []byte(`"summary"`)) {
			return true
		}
		row, err := loadObjBytes(line)
		if err != nil || truthy(row["sessionId"]) && str(row["sessionId"]) != sid {
			return true
		}
		kind := sstr(row["type"])
		if title := sstr(row[map[string]string{"custom-title": "customTitle", "agent-name": "agentName", "ai-title": "aiTitle", "summary": "summary"}[kind]]); title != "" {
			titles[kind] = title
			if kind == "summary" {
				leaf = sstr(row["leafUuid"])
			}
		}
		return true
	})
	a.Title = cmp.Or(titles["custom-title"], titles["agent-name"], titles["ai-title"])
	if a.Title == "" && leaf != "" && logHasRecord(path, leaf) {
		a.Title = titles["summary"]
	}
	return a
}

func logHasRecord(path, uuid string) bool {
	found := false
	_ = eachJSONLine(path, func(line []byte) bool {
		if bytes.Contains(line, []byte(uuid)) {
			row, err := loadObjBytes(line)
			found = err == nil && row["uuid"] == uuid
		}
		return !found
	})
	return found
}

// zcodeAbout reads the session row that heads a ZCode snapshot.
func zcodeAbout(path string) archiveAbout {
	var a archiveAbout
	_ = eachJSONLine(path, func(line []byte) bool {
		if row, err := loadObjBytes(line); err == nil {
			session := obj(row["session"])
			a.Title, a.Folder = sstr(session["title"]), sstr(session["directory"])
			if at, ok := sessionTimestamp(session["time_created"]); ok {
				a.Started = at
			}
		}
		return false
	})
	return a
}
