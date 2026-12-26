package capture

import (
	"errors"
	"os"
	"time"
)

// hermesChats are the conversations of this computer that reflect and the import can read.
func hermesChats() ([]chat, error) {
	db, err := hermesOpen()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer db.Close()
	last := map[string][2]float64{} // the last message's number and time
	err = eachRow(db, "SELECT session_id, MAX(id), MAX(timestamp) FROM messages GROUP BY session_id", nil, func(_ []string, v []any) error {
		id, _ := num(v[1])
		at, _ := num(v[2])
		last[str(v[0])] = [2]float64{id, at}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []chat
	err = eachRow(db, "SELECT * FROM sessions ORDER BY started_at, id", nil, func(cols []string, vals []any) error {
		row := hermesRow(cols, vals)
		sid := str(row["id"])
		if end, has := last[sid]; has && hermesLocal(row) && !truthy(row["archived"]) && !truthy(row["hidden"]) {
			out = append(out, chat{"hermes:" + sid, "hermes", sid, int64(end[0]) + 1, end[1],
				func(start int64, f *recordFilter) (readResult, error) { return readHermes(sid, start, f) }})
		}
		return nil
	})
	return out, err
}

// hermesMeta fills in where a conversation worked and when it began.
func hermesMeta(sid string, m siMeta) siMeta {
	row := hermesSession(sid)
	m.cwd, m.started = sstr(row["cwd"]), m.ended
	if at, ok := num(row["started_at"]); ok && at > 0 && at < float64(m.ended.Unix()) {
		m.started = time.UnixMicro(int64(at * 1e6)).UTC()
	}
	return m
}

// readHermes is readDialogue for a Hermes conversation; offsets are message numbers.
func readHermes(sid string, start int64, filter *recordFilter) (readResult, error) {
	res := readResult{end: start}
	db, err := hermesOpen()
	if err != nil {
		return res, err
	}
	defer db.Close()
	cwd := hermesSessionProject(sid)
	if filter != nil && cwd != "" {
		filter.cwd = cwd
	}
	end := start // past the messages that are not part of the conversation as well
	if err := eachRow(db, "SELECT MAX(id) FROM messages WHERE session_id=?", []any{sid}, func(_ []string, v []any) error {
		if id, ok := v[0].(int64); ok {
			end = max(end, id+1)
		}
		return nil
	}); err != nil {
		return res, err
	}
	err = hermesMessages(db, sid, func(row map[string]any) error { // from the start: what was left out before carries over
		id, _ := row["id"].(int64)
		secs, _ := num(row["timestamp"])
		typed, text := hermesTyped(row), hermesText(row["content"])
		if typed {
			text = hermesPersonText(row["content"])
		}
		calls := sstr(row["tool_calls"])
		record := []any{calls, map[string]any{"directory": hermesFolders(calls, cwd)}}
		if row["role"] == "tool" {
			record = append(record, text)
		}
		if out := filter.leave(record, typed, time.UnixMicro(int64(secs*1e6))); id < start {
			return nil
		} else if !out && typed {
			if text = clean(text); text != "" {
				res.lines = append(res.lines, "사용자: "+head(text, 2000))
				res.users++
			}
		} else if text = pyStrip(text); !out && row["role"] == "assistant" && text != "" {
			res.lines = append(res.lines, "AI: "+head(text, 1500))
		}
		res.end = id + 1
		return nil
	})
	if err == nil {
		res.end = max(res.end, end)
	}
	return res, err
}
