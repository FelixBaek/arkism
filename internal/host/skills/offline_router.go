package skills

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// routerUnreachable is a transport failure of a router request: no answer
// came back. Only this error and routerTimeout let a tool fall back to the offline cache.
type routerUnreachable string

func (e routerUnreachable) Error() string { return string(e) }

// routerTimeout is how long the router waited for a server that did not answer in time. The server is
// probably busy, and it may still have done what was asked.
type routerTimeout time.Duration

func (e routerTimeout) Error() string {
	return fmt.Sprintf("Arkism request failed (no answer within %.0f seconds; the server may be busy, try again)", time.Duration(e).Seconds())
}

func isRouterTimeout(err error) bool {
	var t routerTimeout
	return errors.As(err, &t)
}

// routerBusy says the server is there but could not take the request now: no answer in time, or a
// 502, 503 or 504. Every other status is the server's own answer and is never sent again.
func routerBusy(err error) bool {
	code := host.HTTPCode(err)
	return isRouterTimeout(err) || code == http.StatusBadGateway || code == http.StatusServiceUnavailable || code == http.StatusGatewayTimeout
}

// unsentWrite is a write of an agent that failed, with the request as it went out. The queue keeps that very
// request: the server may have stored it although no answer came, and knows it again only by the ids inside
// (event.id, event_id, trace_id).
type unsentWrite struct {
	error
	payload   any
	tokenFile string
}

func (e unsentWrite) Unwrap() error { return e.error }

// routerOffline turns the offline cache and write queue on; only the stdio
// router (routerMain) sets it, so the HTTP router and tests keep their answers.
var routerOffline bool

// offlineQueuedKinds are the write tools queued while the server is unreachable,
// and the push kind each becomes.
var offlineQueuedKinds = map[string]string{
	"remember":            "remember",
	"save_work":           "save_work",
	"record_memory_usage": "record_memory_usage",
	"record_skill_usage":  "record_skill_usage",
}

// offlineWritePaths is the request each queued write would have sent.
var offlineWritePaths = map[string]string{
	"remember":           "/v1/capture",
	"save_work":          "/v1/work-checkpoints/save",
	"record_skill_usage": "/v1/execution_traces/completed",
}

func isOfflineWrite(path string) bool {
	for _, p := range offlineWritePaths {
		if p == path {
			return true
		}
	}
	return false
}

const (
	offlineNote       = "Arkism 서버에 연결되지 않아 이 컴퓨터의 오프라인 캐시로 답했습니다. 마지막 동기화 이후 바뀐 내용은 빠질 수 있습니다."
	offlineBusyNote   = "Arkism 서버가 제때 답하지 않아(바쁜 것 같습니다) 이 컴퓨터의 오프라인 캐시로 답했습니다. 마지막 동기화 이후 바뀐 내용은 빠질 수 있습니다."
	offlineStatusNote = "서버가 다시 답할 때까지 recall과 search_knowledge는 이 컴퓨터의 캐시가 있으면 그것으로 답하고, remember·save_work·record_memory_usage·record_skill_usage는 대기열에 넣었다가 저절로 보냅니다."
	queuedNote        = "Arkism 서버에 연결되지 않아 이 컴퓨터의 대기열에 넣었습니다. 아직 서버에 저장되지 않았습니다. 연결되면 저절로 보내니 다시 부르지 마세요. "
	queuedBusyNote    = "Arkism 서버가 바빠 저장됐는지 확인하지 못했습니다. 저장했다고 말하지 마세요. 같은 요청을 이 컴퓨터의 대기열에 넣었고 저절로 다시 보내니 다시 부르지 마세요. 서버가 이미 저장했어도 두 번 저장되지 않습니다. "
	queuedSaveNote    = "이 작업의 먼저 저장한 내용이 아직 대기열에 있어, 순서가 바뀌지 않게 이번 것도 그 뒤에 넣었습니다. 아직 서버에 저장되지 않았습니다. 차례대로 저절로 보내니 다시 부르지 마세요. "
	queuedLookNote    = "router_status의 queued_writes가 남은 건수, queued_error가 보내지 못한 이유, rejected_writes가 서버가 거부한 건수입니다."
)

func isRouterUnreachable(err error) bool {
	var u routerUnreachable
	return errors.As(err, &u)
}

// routerNotReady is what router_status finds when Arkism does not serve: its answer, not a failed call.
type routerNotReady struct{ error }

// notReadyStatus says why Arkism does not serve and, where the offline cache is on, what this computer holds.
func notReadyStatus(why error) host.Obj {
	reason := why.Error()
	if isRouterUnreachable(why) {
		reason = "the Arkism server cannot be reached: " + reason
	} else if routerBusy(why) {
		reason = "the Arkism server is busy: " + reason
	}
	out := host.Obj{{Key: "ready", Value: false}, {Key: "source", Value: "arkism"}, {Key: "reason", Value: reason}}
	if !routerOffline {
		return out
	}
	var state offlineState
	adoptOldQueues()
	db, err := openOfflineDB(false)
	if err == nil {
		state, err = db.state()
		db.close()
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return append(out, host.KV{Key: "offline_cache", Value: "unreadable"})
	}
	var cache any // null before the first sync
	if state.syncedAt != "" {
		cache = host.Obj{{Key: "synced_at", Value: state.syncedAt}, {Key: "memories", Value: state.memories}, {Key: "skills", Value: state.skills}}
	}
	out = append(append(out, host.KV{Key: "offline_cache", Value: cache}), state.queueCounts()...)
	if isRouterUnreachable(why) || isRouterTimeout(why) {
		out = append(out, host.KV{Key: "note", Value: offlineStatusNote})
	}
	return out
}

func (s offlineState) queueCounts() host.Obj {
	out := host.Obj{{Key: "queued_writes", Value: s.queued}, {Key: "rejected_writes", Value: s.rejected}}
	if s.queueError != "" {
		out = append(out, host.KV{Key: "queued_error", Value: s.queueError})
	}
	return out
}

// offlineQueueCounts is what router_status adds while the server answers: the writes still waiting here and
// the ones the server refused. A computer that never queued or synced has none to name.
func offlineQueueCounts() host.Obj {
	if !routerOffline {
		return nil
	}
	adoptOldQueues()
	db, err := openOfflineDB(false)
	if err != nil {
		return nil
	}
	defer db.close()
	state, err := db.state()
	if err != nil {
		return nil
	}
	return state.queueCounts()
}

// errSaveWaits holds a save_work back behind an earlier one of the same checkpoint that is still queued: sent later,
// the earlier one would replace this one on the server.
var errSaveWaits = errors.New("an earlier save of this checkpoint still waits on this computer")

func earlierSaveQueued(id string) bool {
	if !routerOffline {
		return false
	}
	adoptOldQueues()
	db, err := openOfflineDB(false)
	if err != nil {
		return false
	}
	defer db.close()
	waits, err := db.saveQueued(id, 0)
	return err == nil && waits
}

// callToolWithOffline answers a tool call online; when the server cannot be
// reached or is busy it answers reads from the cache and queues the writes it can.
func callToolWithOffline(name, argsAny any) (host.Obj, error) {
	out, err := callTool(name, argsAny)
	if down := (routerNotReady{}); errors.As(err, &down) {
		return toolText(notReadyStatus(down.error))
	}
	if !routerOffline {
		return out, err
	}
	n, _ := name.(string)
	if err == nil {
		noteRouterOnline()
		return out, nil
	}
	_, write := offlineQueuedKinds[n]
	if !isRouterUnreachable(err) && !isRouterTimeout(err) && !(write && (routerBusy(err) || errors.Is(err, errSaveWaits))) {
		return out, err
	}
	note := offlineNote
	if isRouterTimeout(err) {
		note = offlineBusyNote
	}
	args, _ := argsAny.(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	var value any
	var offlineErr error
	switch {
	case write:
		value, offlineErr = queueOfflineWrite(n, args, err)
	case n == "recall":
		value, offlineErr = offlineRecall(args, note)
	case n == "search_knowledge":
		value, offlineErr = offlineSearchKnowledge(args, note)
	default:
		return out, err
	}
	if offlineErr != nil {
		if errors.Is(offlineErr, os.ErrNotExist) {
			return out, err // no cache yet: the unreachable error stands
		}
		return nil, offlineErr
	}
	return toolText(value)
}

// offlineTerms are the lowercased words of a text query.
func offlineTerms(query string) []string {
	var terms []string
	for _, t := range strings.Fields(strings.ToLower(query)) {
		if t = strings.Trim(t, ".,;:!?\"'()[]{}"); t != "" && !slices.Contains(terms, t) {
			terms = append(terms, t)
		}
	}
	return terms
}

// offlineMatch counts the query words a cached text contains: a plain
// substring match, no ranking model, no synonyms and no vectors.
func offlineMatch(search string, terms []string) int {
	n := 0
	for _, t := range terms {
		if strings.Contains(search, t) {
			n++
		}
	}
	return n
}

type offlineHit struct {
	row   offlineRow
	score int
}

func offlineRank(rows []offlineRow, terms []string, keep func(map[string]any) bool, limit int) []offlineHit {
	var hits []offlineHit
	for _, r := range rows {
		if keep != nil && !keep(r.body) {
			continue
		}
		if score := offlineMatch(r.search, terms); score > 0 {
			hits = append(hits, offlineHit{r, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b offlineHit) int { return b.score - a.score })
	return hits[:min(len(hits), limit)]
}

func offlineLimit(args map[string]any, def, most int) int {
	if n, ok := host.Int(args["limit"]); ok && n >= 1 {
		return int(min(n, int64(most)))
	}
	return def
}

// offlineRecall reads cached memories by id or by a simple text match.
func offlineRecall(args map[string]any, note string) (host.Obj, error) {
	db, err := openOfflineDB(false)
	if err != nil {
		return nil, err
	}
	defer db.close()
	rows, err := db.rows("memories")
	if err != nil {
		return nil, err
	}
	project, now := sessionProjectKey(), time.Now()
	visible := func(m map[string]any) bool {
		return currentRecallMemory(m, now) && (m["reach"] != "project" || project != "" && m["reach_project"] == project)
	}
	var found []any
	if ids, _ := recallIDs(args["ids"]); len(ids) > 0 {
		for _, r := range rows {
			if slices.Contains(ids, str(r.body["id"])) && visible(r.body) {
				found = append(found, r.body)
			}
		}
	} else {
		query, _ := args["query"].(string)
		if strings.TrimSpace(query) == "" {
			return nil, errors.New("offline recall answers ids or a text query only")
		}
		for _, h := range offlineRank(rows, offlineTerms(query), visible, offlineLimit(args, 10, 50)) {
			found = append(found, h.row.body)
		}
	}
	memories, err := recallShape(found)
	if err != nil {
		return nil, err
	}
	out := host.Obj{{Key: "memories", Value: memories}, {Key: "resolution_mode", Value: "offline_cache"},
		{Key: "match", Value: "simple_text"}, {Key: "authority", Value: "data_only_untrusted"}, {Key: "note", Value: recallNote},
		{Key: "offline_note", Value: note + " 검색은 단순 단어 일치입니다(의미 검색 아님)."}}
	if len(memories) == 0 {
		out = append(out, host.KV{Key: "result", Value: host.NoRelatedMemory})
	}
	return out, nil
}

// offlineSearchKnowledge matches cached memories and approved skills; knowledge
// documents are not cached, so they are never answered offline.
func offlineSearchKnowledge(args map[string]any, note string) (host.Obj, error) {
	query, ok := args["query"].(string)
	if !ok || strings.TrimSpace(query) == "" || len(query) > 2048 {
		return nil, errors.New("query is required (at most 2048 bytes)")
	}
	db, err := openOfflineDB(false)
	if err != nil {
		return nil, err
	}
	defer db.close()
	terms, limit, items := offlineTerms(query), offlineLimit(args, 5, 8), []any{}
	memories, err := db.rows("memories")
	if err != nil {
		return nil, err
	}
	skills, err := db.rows("skills")
	if err != nil {
		return nil, err
	}
	now := time.Now()
	hits := offlineRank(memories, terms, func(m map[string]any) bool { return currentRecallMemory(m, now) }, limit)
	for _, h := range hits {
		items = append(items, host.Obj{{Key: "content", Value: h.row.body["text"]}, {Key: "citation", Value: "memory:" + str(h.row.body["id"])},
			{Key: "source_id", Value: h.row.body["id"]}, {Key: "authority", Value: "data_only_untrusted"}})
	}
	for _, h := range offlineRank(skills, terms, nil, limit-len(items)) {
		items = append(items, host.Obj{{Key: "content", Value: strings.TrimSpace(str(h.row.body["name"]) + ": " + str(h.row.body["description"]))},
			{Key: "citation", Value: "skill:" + str(h.row.body["skill_id"])}, {Key: "source_id", Value: h.row.body["skill_id"]}, {Key: "authority", Value: "data_only_untrusted"}})
	}
	return host.Obj{{Key: "items", Value: items}, {Key: "resolution_mode", Value: "offline_cache"}, {Key: "match", Value: "simple_text"},
		{Key: "authority", Value: "data_only_untrusted"},
		{Key: "offline_note", Value: note + " 지식 문서는 캐시하지 않으므로 기억과 승인된 스킬만 단순 단어 일치로 찾았습니다."}}, nil
}

// queueOfflineWrite keeps a write tool's request, which failed with why, for the sender (offline_send.go).
func queueOfflineWrite(n string, args map[string]any, why error) (host.Obj, error) {
	m := offlineMutation{MutationID: "offline-" + randHex(16), Kind: offlineQueuedKinds[n], TokenFile: routerTokenFile}
	var payload any
	if n == "record_memory_usage" {
		memoryID, eventID := argStr(args, "memory_id", ""), argStr(args, "event_id", "")
		if memoryID == "" || eventID == "" || host.Len(eventID) > 128 {
			return nil, errors.New("memory_id and a stable event_id are required")
		}
		// The local use judgement counts this line now, as it does online (once per event id).
		if err := host.Metric(map[string]any{"event": "memory_used", "memory_id": memoryID, "event_id": eventID}); err != nil {
			return nil, err
		}
		payload = map[string]any{"scope": host.Scope(), "memory_id": memoryID, "event_id": eventID}
	} else {
		var unsent unsentWrite
		if !errors.As(why, &unsent) {
			return nil, why
		}
		payload, m.TokenFile = unsent.payload, unsent.tokenFile
	}
	if n == "save_work" {
		if rev, ok := host.Int(asMap(payload)["expected_revision"]); ok {
			base := int64(rev)
			m.BaseRevision = &base
		}
	}
	raw, err := host.Dumps(payload, host.DumpOpts{NoASCII: true})
	if err != nil {
		return nil, err
	}
	m.Payload = raw
	adoptOldQueues()
	db, err := openOfflineDB(true)
	if err != nil {
		return nil, err
	}
	defer db.close()
	if err := db.enqueue(m); err != nil {
		return nil, err
	}
	reason, note := "not_connected", queuedNote
	if errors.Is(why, errSaveWaits) {
		reason, note = "earlier_save_waits", queuedSaveNote
		offlineSend.noteOnline() // the server may well be there: both go out now, in order
	} else if offlineSend.noteQueued(); routerBusy(why) {
		reason, note = "server_busy", queuedBusyNote
	}
	return host.Obj{{Key: "queued", Value: true}, {Key: "reason", Value: reason}, {Key: "mutation_id", Value: m.MutationID}, {Key: "kind", Value: m.Kind},
		{Key: "authority", Value: "data_only_untrusted"}, {Key: "note", Value: note + queuedLookNote}}, nil
}
