package skills

import (
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// routerUnreachable is a transport failure of a router request: no answer
// came back. Only this error lets a tool fall back to the offline cache.
type routerUnreachable string

func (e routerUnreachable) Error() string { return string(e) }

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

const offlineNote = "Arkism 서버에 연결되지 않아 이 컴퓨터의 오프라인 캐시로 답했습니다. 마지막 동기화 이후 바뀐 내용은 빠질 수 있습니다."

const offlineStatusNote = "서버에 연결될 때까지 recall과 search_knowledge는 이 컴퓨터의 캐시가 있으면 그것으로 답하고, remember·save_work·record_memory_usage·record_skill_usage는 대기열에 넣었다가 연결되면 보냅니다."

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
	}
	out := host.Obj{{Key: "ready", Value: false}, {Key: "source", Value: "arkism"}, {Key: "reason", Value: reason}}
	if !routerOffline {
		return out
	}
	var state offlineState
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
	out = append(out, host.KV{Key: "offline_cache", Value: cache}, host.KV{Key: "queued_writes", Value: state.queued}, host.KV{Key: "rejected_writes", Value: state.rejected})
	if isRouterUnreachable(why) {
		out = append(out, host.KV{Key: "note", Value: offlineStatusNote})
	}
	return out
}

// callToolWithOffline answers a tool call online; when the server cannot be
// reached it answers reads from the cache and queues the writes it can.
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
	if !isRouterUnreachable(err) {
		return out, err
	}
	args, _ := argsAny.(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	var value any
	var offlineErr error
	switch n {
	case "recall":
		value, offlineErr = offlineRecall(args)
	case "search_knowledge":
		value, offlineErr = offlineSearchKnowledge(args)
	case "remember", "save_work", "record_memory_usage", "record_skill_usage":
		value, offlineErr = queueOfflineWrite(n, args)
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
func offlineRecall(args map[string]any) (host.Obj, error) {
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
		{Key: "offline_note", Value: offlineNote + " 검색은 단순 단어 일치입니다(의미 검색 아님)."}}
	if len(memories) == 0 {
		out = append(out, host.KV{Key: "result", Value: host.NoRelatedMemory})
	}
	return out, nil
}

// offlineSearchKnowledge matches cached memories and approved skills; knowledge
// documents are not cached, so they are never answered offline.
func offlineSearchKnowledge(args map[string]any) (host.Obj, error) {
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
		{Key: "offline_note", Value: offlineNote + " 지식 문서는 캐시하지 않으므로 기억과 승인된 스킬만 단순 단어 일치로 찾았습니다."}}, nil
}

// offlineCapturer stands in for the network while a write tool runs again
// offline: the one write request it expects is kept for the queue, every
// other request answers unreachable.
type offlineCapturer struct {
	path      string
	payload   any
	tokenFile string
}

var offlineCapture *offlineCapturer

var errOfflineCaptured = errors.New("offline write captured")

func (c *offlineCapturer) take(path string, payload any, tokenFile string) (map[string]any, error) {
	if path != c.path || payload == nil || c.payload != nil {
		return nil, routerUnreachable("Arkism request failed")
	}
	c.payload, c.tokenFile = payload, tokenFile
	return nil, errOfflineCaptured
}

// captureOfflineWrite runs the tool again with its write request kept instead of sent, so the
// queued body is exactly what the tool would have posted, after the tool's own checks.
func captureOfflineWrite(n string, args map[string]any) (*offlineCapturer, error) {
	capture := &offlineCapturer{path: offlineWritePaths[n]}
	offlineCapture = capture
	_, err := callTool(n, args)
	offlineCapture = nil
	if !errors.Is(err, errOfflineCaptured) {
		if err == nil {
			err = errors.New("offline: the write was not captured")
		}
		return nil, err
	}
	return capture, nil
}

// queueOfflineWrite keeps a write tool's request for the next arkism sync.
func queueOfflineWrite(n string, args map[string]any) (host.Obj, error) {
	m := offlineMutation{MutationID: "offline-" + randHex(16), Kind: offlineQueuedKinds[n], TokenFile: routerTokenFile}
	var payload any
	if n == "record_memory_usage" {
		memoryID, eventID := argStr(args, "memory_id", ""), argStr(args, "event_id", "")
		if memoryID == "" || eventID == "" || host.Len(eventID) > 128 {
			return nil, errors.New("memory_id and a stable event_id are required")
		}
		// The local use judgement counts this line now, as it does online.
		if err := host.Metric(map[string]any{"event": "memory_used", "memory_id": memoryID, "event_id": eventID}); err != nil {
			return nil, err
		}
		payload = map[string]any{"scope": host.Scope(), "memory_id": memoryID, "event_id": eventID}
	} else {
		capture, err := captureOfflineWrite(n, args)
		if err != nil {
			return nil, err
		}
		payload, m.TokenFile = capture.payload, capture.tokenFile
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
	db, err := openOfflineDB(true)
	if err != nil {
		return nil, err
	}
	defer db.close()
	if err := db.enqueue(m); err != nil {
		return nil, err
	}
	return host.Obj{{Key: "queued", Value: true}, {Key: "mutation_id", Value: m.MutationID}, {Key: "kind", Value: m.Kind},
		{Key: "authority", Value: "data_only_untrusted"},
		{Key: "note", Value: "Arkism 서버에 연결되지 않아 이 컴퓨터의 대기열에 넣었습니다. 아직 서버에 저장되지 않았습니다. 연결되면 arkism sync(또는 자동 동기화)가 보내며, 서버가 평소와 같은 검사로 적용·중복·충돌·거부를 판정합니다."}}, nil
}
