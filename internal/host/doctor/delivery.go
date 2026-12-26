package doctor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host/capture"
)

// checkServer looks at the server behind this computer's agents: directly on the server itself, over
// the agents' own SSH connection on a PC. What the server's own doctor finds wrong there is repeated.
// unreachable is the status when the server does not answer a PC.
func (e *env) checkServer(unreachable string) []Check {
	if e.serverClient != "" {
		const restart = "Arkism 서버(memoryd)가 켜져 있는지 확인하고 다시 시작하세요"
		return []Check{e.checkReady("server.readyz", "서버 Arkism", e.serverURL, restart, restart)}
	}
	data, err := e.serverDoctor()
	if errors.Is(err, capture.ErrServerClient) {
		return []Check{{ID: "server.client", Status: unreachable, Message: "서버에 연결했지만 서버의 arkism 명령을 실행하지 못함: 에이전트의 기록이 전달되지 않음",
			Fix: "서버에 Arkism을 다시 설치하거나 ARKISM_SERVER_BIN 경로를 확인하세요"}}
	}
	if err != nil {
		return []Check{{ID: "server.ssh", Status: unreachable, Message: "서버에 SSH로 연결하지 못함: 에이전트의 기록이 이 PC에 남아 있음",
			Fix: "서버가 켜져 있는지, 앱의 연결 설정과 SSH 키가 맞는지 확인하세요"}}
	}
	out := []Check{{ID: "server.ssh", Status: OK, Message: "서버에 SSH로 연결됨"}}
	var remote Report
	if json.Unmarshal(data, &remote) != nil || len(remote.Checks) == 0 {
		return append(out, Check{ID: "server.doctor", Status: Warn, Message: "서버의 진단 결과를 읽지 못함", Fix: "서버의 Arkism을 업데이트하세요"})
	}
	if !slices.ContainsFunc(remote.Checks, func(c Check) bool { return c.ID == "server.readyz" }) {
		out = append(out, Check{ID: "server.doctor", Status: Warn, Message: "서버 API와 수집 대기열의 상태를 알 수 없음: 서버의 Arkism이 오래된 버전일 수 있음", Fix: "서버의 Arkism을 업데이트하세요"})
	}
	for _, c := range remote.Checks {
		if c.Status == OK || c.ID != "server.readyz" && c.ID != "capture.settings" && c.ID != "expired" && c.ID != "offline.writes" && !strings.HasPrefix(c.ID, "queue.") {
			continue
		}
		if c.Status != Fail {
			c.Status = Warn
		}
		c.ID = "server." + strings.TrimPrefix(c.ID, "server.")
		if !strings.HasPrefix(c.Message, "서버") {
			c.Message = "서버: " + c.Message
		}
		if c.Fix != "" {
			c.Fix = "서버에서: " + c.Fix
		}
		out = append(out, c)
	}
	return out
}

// outboxes are the folders where the PC hooks keep each prompt until the server confirms it.
func (e *env) outboxes() []queue {
	var out []queue
	found, _ := filepath.Glob(filepath.Join(e.folder(), "spool", "*"))
	sort.Strings(found)
	for _, d := range found {
		if isDir(d) {
			out = append(out, queue{filepath.Base(d), d})
		}
	}
	return out
}

func (e *env) checkOutbox() []Check {
	var out []Check
	for _, q := range e.outboxes() {
		paths := jobFiles(q.dir)
		if len(paths) == 0 {
			continue
		}
		c := Check{ID: "unsent." + q.origin, Status: OK, Message: fmt.Sprintf("%s 보내는 중 %d건", q.origin, len(paths)),
			Details: map[string]any{"unsent": len(paths)}}
		if age := oldest(paths); age >= time.Minute { // a hook gives up well before that
			c.Status = Warn
			c.Message = fmt.Sprintf("%s 보내지 못한 기록 %d건, 가장 오래된 것 %s", q.origin, len(paths), ago(age))
			c.Fix = "연결이 되면 다음 대화 때부터 차례로 보냅니다. 7일이 지나면 지워집니다"
		}
		out = append(out, c)
	}
	return out
}

// checkOfflineWrites counts what agents saved through the MCP tools (remember, save_work, ...) that waits on this
// computer because the server was away or busy, and what the server then refused. It never shows a text.
func (e *env) checkOfflineWrites() []Check {
	if e.offlineWrites == nil {
		return nil
	}
	w, err := e.offlineWrites()
	if err != nil {
		return []Check{{ID: "offline.writes", Status: Warn, Message: "에이전트가 저장하려던 것이 남아 있는지 읽지 못함", Fix: "arkism sync"}}
	}
	if w.Queued+w.Rejected == 0 {
		return nil
	}
	c := Check{ID: "offline.writes", Status: Warn, Details: map[string]any{"queued": w.Queued, "rejected": w.Rejected}}
	var said, fix []string
	if w.Queued > 0 {
		said = append(said, fmt.Sprintf("에이전트가 저장하려던 것 %d건을 아직 서버로 보내지 못함(가장 오래된 것 %s)", w.Queued, ago(time.Since(w.OldestQueued))))
		switch w.Error {
		case "":
			fix = append(fix, "저장하려던 에이전트가 켜져 있으면 저절로 보냅니다. 바로 보내거나, 켜도 남아 있으면 arkism sync")
		case "http_401", "http_403", "token_unreadable":
			said[0] += ", 최근 오류 " + w.Error
			fix = append(fix, "에이전트가 쓰는 토큰 파일과 그 권한을 확인한 뒤 arkism sync")
		default:
			fix = append(fix, "서버가 답하면 저절로 보냅니다. 바로 보내거나, 답하는데도 남아 있으면 arkism sync")
			if codeRe.MatchString(w.Error) {
				said[0] += ", 최근 오류 " + w.Error
			}
		}
		c.Details["oldest_queued_at"] = w.OldestQueued.UTC().Format(time.RFC3339)
	}
	if w.Rejected > 0 {
		said = append(said, fmt.Sprintf("서버가 받지 않은 것 %d건(가장 오래된 것 %s)", w.Rejected, ago(time.Since(w.OldestRejected))))
		fix = append(fix, "받지 않은 이유는 arkism sync 가 보여 주고, arkism sync --clear-rejected 가 지웁니다")
		c.Details["oldest_rejected_at"] = w.OldestRejected.UTC().Format(time.RFC3339)
	}
	c.Message, c.Fix = strings.Join(said, ", "), strings.Join(fix, ". ")
	return []Check{c}
}

// checkExpired counts the prompts that no server took for seven days. The queues report their own.
func (e *env) checkExpired() []Check {
	n := 0
	for _, q := range e.outboxes() {
		n += len(expiredCopies(q.dir))
	}
	if n == 0 {
		return nil
	}
	return []Check{{ID: "expired", Status: Warn, Message: fmt.Sprintf("최근 7일 동안 서버로 보내지 못하고 지워진 기록 %d건", n),
		Fix:     "위의 연결 문제를 먼저 고치세요. 원래 대화는 에이전트에 남아 있어 arkism import-sessions 로 다시 읽을 수 있습니다",
		Details: map[string]any{"expired": n}}}
}

// oldest is how long the longest-waiting job has waited since its file was written. Every failed try
// writes the file again, so a tried job counts from the time it was queued.
func oldest(paths []string) time.Duration {
	var age time.Duration
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		at := fi.ModTime()
		if obj, err := readJSON(p); err == nil && obj["last_error"] != nil {
			queued, _ := obj["queued_at"].(string)
			if t, err := time.Parse(time.RFC3339, queued); err == nil {
				at = t
			}
		}
		age = max(age, time.Since(at))
	}
	return age
}

func ago(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%d일 전", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%d시간 전", int(d.Hours()))
	}
	return fmt.Sprintf("%d분 전", int(d.Minutes()))
}
