package crew

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// cliQuota is what the subscription behind a CLI's sign-in has left.
type cliQuota struct {
	Status    string           `json:"status"` // ok, expired, unavailable
	Quotas    []map[string]any `json:"quotas"`
	CheckedAt string           `json:"checked_at"`
}

// quotaReaders are the CLIs without account profiles that can say what is left.
var quotaReaders = map[string]func(home string, now time.Time) cliQuota{
	"gemini": func(home string, now time.Time) cliQuota { return readGeminiQuota(home, host.AgentsState, now) },
	"agy":    readAgyQuota,
}

// keptQuota is the answer kept in the file path while it is younger than age, else the one fetch brings now.
func keptQuota(path string, age time.Duration, now time.Time, fetch func() cliQuota) cliQuota {
	var q cliQuota
	raw, _ := os.ReadFile(path)
	kept := json.NewDecoder(bytes.NewReader(raw))
	kept.UseNumber() // 3 stays 3: the server refuses the whole report over a 3.0
	if kept.Decode(&q) == nil {
		if at, err := time.Parse(time.RFC3339, q.CheckedAt); err == nil && now.Sub(at) < age {
			return q
		}
	}
	q = fetch()
	if raw, err := json.Marshal(q); err == nil && os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = os.WriteFile(path, raw, 0o600)
	}
	return q
}

// Antigravity's own `agy usage` prints what is left without starting a conversation, one limit a line:
// model group, limit, left, and the time it starts again when that is known, with tabs between.

const (
	agyUsageFile = "agy-usage.json"
	agyUsageFor  = 10 * time.Minute // each look starts the program
)

var (
	agyGroupEnd  = regexp.MustCompile(`(?i)\s+models$`)
	agyGroupHead = regexp.MustCompile(`^[A-Za-z0-9]{1,15}`)
)

func readAgyQuota(home string, now time.Time) cliQuota {
	return keptQuota(stateFile(agyUsageFile), agyUsageFor, now, func() cliQuota {
		q := cliQuota{Status: "unavailable", Quotas: []map[string]any{}, CheckedAt: now.UTC().Format(time.RFC3339)}
		var out []byte
		if host.RunAgy(host.Bin("ARKISM_AGY_BIN", "agy"), home, &out, "usage") != nil {
			return q
		}
		for _, line := range pySplitlines(newlines(string(out))) {
			if quota, ok := agyLimit(strings.Split(line, "\t")); ok && len(q.Quotas) < 12 { // the server takes 12
				q.Status, q.Quotas = "ok", append(q.Quotas, quota)
			}
		}
		return q
	})
}

// agyLimit is one line of `agy usage` as a quota row; ok is false for one without a percentage, a known limit or a group.
func agyLimit(row []string) (quota map[string]any, ok bool) {
	if len(row) < 3 {
		return nil, false
	}
	window := ""
	for word, name := range map[string]string{"week": "week", "five hour": "5h", "dai": "day"} {
		if strings.Contains(strings.ToLower(row[1]), word) {
			window = name
		}
	}
	group := strings.ReplaceAll(agyGroupEnd.ReplaceAllString(strings.TrimSpace(row[0]), ""), " and ", ", ")
	first := agyGroupHead.FindString(group)
	percent, isPercent := strings.CutSuffix(strings.TrimSpace(row[2]), "%")
	left, err := strconv.ParseFloat(percent, 64)
	if window == "" || first == "" || !isPercent || err != nil || !(left >= 0 && left <= 100) {
		return nil, false
	}
	if len(group) > 40 { // more than the server takes
		group = first
	}
	whole := int(left)
	if whole == 0 && left > 0 {
		whole = 1 // 0 keeps the group's models out of the routing until the limit starts again
	}
	quota = map[string]any{"window": window + "-" + group, "model": "antigravity-" + strings.ToLower(first), "left_pct": whole}
	if len(row) > 3 {
		if at, err := time.Parse(time.RFC3339, strings.TrimSpace(row[3])); err == nil {
			quota["resets_at"] = at.UTC().Format(time.RFC3339)
		}
	}
	return quota, true
}
