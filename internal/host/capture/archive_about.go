package capture

import (
	"bytes"
	"cmp"
)

// archiveAbout is what a session's own log says about it: the title its agent or person gave it, the folder
// it ran in and when it began. A log that says nothing leaves it empty; nothing is made from the talk itself.
type archiveAbout struct {
	Title, Folder string
	Started       float64
}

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
