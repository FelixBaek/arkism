package crew

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/flowresult"
	"github.com/FelixBaek/arkism/internal/host"
)

func startRunNodes(c map[string]any, handle string, flow bool) (map[string]any, error) {
	if flow && !in([]string{"workflow", "agent", "team"}, pyStr(c["type"])) {
		return nil, crewErr(fmt.Sprintf("%s(이)라는 FLOW 작업을 찾지 못했어요", strings.TrimSpace(handle)))
	}
	if !flow && c["type"] != "workflow" {
		return nil, crewErr(fmt.Sprintf("$%s(이)라는 워크플로우를 찾지 못했어요", strings.TrimLeft(strings.TrimSpace(handle), "$")))
	}
	nodes := map[string]any{}
	for _, n := range list(obj(c["graph"])["nodes"]) {
		if id := obj(n)["id"]; truthy(id) {
			nodes[pyStr(id)] = map[string]any{"status": "pending"}
		}
	}
	if c["type"] == "workflow" && len(nodes) == 0 {
		return nil, crewErr("이 워크플로우에는 아직 단계가 없어요")
	}
	return nodes, nil
}

// Capabilities describe the current server/compiler boundary. A failed or old
// capability endpoint must not silently start through a less constrained path.
// direct is true for an expert whose own agent-runner connection is all that
// keeps it off the FLOW path: a direct question runs on that connection, and
// nowhere else (guide/agent-backends.md).
func requireFlowCapabilities(item, part map[string]any) (direct bool, err error) {
	id := pyStr(item["id"])
	if !runIDRe.MatchString(id) {
		return false, crewErr("FLOW 작업 id가 올바르지 않아요")
	}
	capability, err := apiGet("/v1/flow/capabilities/"+pyQuote(id, "")+"?"+scopeQuery(), 15*time.Second)
	if err != nil {
		return false, apiErr(err)
	}
	if capability["supported"] == true {
		return false, nil
	}
	unsupported := stringList(capability["unsupported"])
	if c := obj(part["crew"]); c["type"] == "agent" && !truthy(c["workflow"]) && slices.Equal(unsupported, []string{pyStr(part["id"]) + ":backend"}) && onlyAsks(item, part) {
		return true, nil
	}
	if len(unsupported) > 0 {
		say := fmt.Sprintf("이 FLOW 실행 경로에서 지원하지 않는 설정: %s. 기존 설정은 보존했어요", strings.Join(unsupported, ", "))
		if w := obj(item["crew"]); w["type"] == "workflow" && !slices.ContainsFunc(unsupported, func(s string) bool { return !strings.HasSuffix(s, ":backend") }) {
			say += ". 외부 실행기 연결에서 일하는 전문가가 든 워크플로우는 $" + pyStr(w["handle"]) + "처럼 $이름으로 불러 주세요"
		}
		return false, crewErr(say)
	}
	return false, crewErr("이 작업은 아직 공통 FLOW 실행을 지원하지 않아요. 기존 설정은 보존했어요")
}

// onlyAsks tells whether calling item does nothing but ask the expert part: it is the expert, or the workflow that
// `crew convert` made around it, with nothing added since. A step or a limit of its own would be left out otherwise.
func onlyAsks(item, part map[string]any) bool {
	id, w := pyStr(part["id"]), obj(item["crew"])
	if pyStr(item["id"]) == id {
		return true
	}
	made := wrapperCrew(id, obj(part["crew"]))
	for k, v := range w {
		if _, same := made[k]; truthy(v) && !same && !in([]string{"role", "category", "avatar", "cover", "trigger", "enabled"}, k) {
			return false
		}
	}
	return slices.Equal(graphShape(w), graphShape(made))
}

// graphShape is what a workflow's graph does: its steps with their settings and the lines between them, not their
// names and places.
func graphShape(c map[string]any) []string {
	g, kinds, shape := obj(c["graph"]), map[string]string{}, []string{}
	for _, n := range list(g["nodes"]) {
		step := obj(n)
		kinds[pyStr(step["id"])] = pyStr(step["type"])
		line := "step " + pyStr(step["type"])
		config := obj(step["config"])
		for _, k := range slices.Sorted(maps.Keys(config)) {
			if v := strings.TrimSpace(pyStr(config[k])); v != "" {
				line += "\n" + k + "=" + v
			}
		}
		shape = append(shape, line)
	}
	for _, e := range list(g["edges"]) {
		line := obj(e)
		shape = append(shape, fmt.Sprintf("line %s>%s %v %v", kinds[pyStr(line["from"])], kinds[pyStr(line["to"])], getOr(line, "port", ""), getOr(line, "max", "")))
	}
	slices.Sort(shape)
	return shape
}

// Child waits carry the durable child link and observed decision revision.
// Keep the parent node identity for the server's checked decision relay.
func runDecisionWait(st map[string]any) any {
	if st["status"] != "waiting" {
		return nil
	}
	w := obj(st["waiting"])
	if w["kind"] == "child" {
		if w["decision_kind"] != "approval" && w["decision_kind"] != "budget" {
			return nil
		}
		out := host.Obj{}
		for _, key := range []string{"node_id", "question", "kind", "child_run_id", "child_kind", "decision_kind"} {
			out = append(out, host.KV{Key: key, Value: getOr(w, key, "")})
		}
		if revision, present := w["child_revision"]; present {
			out = append(out, host.KV{Key: "child_revision", Value: revision})
		}
		return out
	}
	if w["kind"] != "approval" && w["kind"] != "budget" {
		return nil
	}
	if id, ok := w["node_id"].(string); ok {
		if _, decided := obj(st["decisions"])[id]; decided {
			return nil
		}
	}
	return host.Obj{{Key: "node_id", Value: getOr(w, "node_id", "")}, {Key: "question", Value: getOr(w, "question", "")}}
}

// Preserve full terminal node outputs; Summary is intentionally size limited.
func workflowResult(st map[string]any) string {
	raw, _ := json.Marshal(st)
	return flowresult.Text(raw)
}

func waitWorkflow(id, kind string, wait float64) (map[string]any, error) {
	if kind == "" || kind == "workflow" {
		return waitRun(id, wait, nil)
	}
	if !runIDRe.MatchString(id) || !in([]string{"assist", "meeting"}, kind) {
		return nil, crewErr("실행 종류나 id가 올바르지 않아요")
	}
	path := "/v1/crew/" + map[string]string{"assist": "assists", "meeting": "meetings"}[kind] + "/" + pyQuote(id, "") + "?" + scopeQuery()
	get := func() (map[string]any, error) { r, e := apiGet(path, 15*time.Second); return r, apiErr(e) }
	r, err := get()
	if err != nil {
		return nil, err
	}
	return pollView(wait, r, get, func(rec map[string]any) map[string]any {
		if kind == "meeting" {
			v := meetingView(id, obj(rec["crew_meeting"]))
			v["run_kind"] = kind
			v["terminal"] = in([]string{"succeeded", "failed", "stopped", "partial"}, pyStr(v["status"]))
			return v
		}
		return assistView(id, rec)
	})
}

func cancelWorkflow(id, kind string) (map[string]any, error) {
	switch kind {
	case "", "workflow":
	default:
		return nil, crewErr("전문가에게 한 질문은 멈출 수 없어요. 답이 와도 쓰지 않으면 돼요")
	case "meeting":
		return nil, crewErr("팀 회의는 이 도구로 멈출 수 없어요. 디스코드에서 연 회의는 `/회의 멈춤`으로, 다른 회의는 API로 멈춰 주세요: POST /v1/crew/meetings/" + id + "/stop")
	}
	r, err := getRun(id)
	if err != nil {
		return nil, err
	}
	st := obj(r["crew_run"])
	if in([]string{"succeeded", "failed", "stopped"}, pyStr(st["status"])) {
		return runView(r), nil
	}
	if pyStr(st["invocation_mode"]) != "flow" {
		return stopCallRun(id, r, st)
	}
	// An explicit stop endpoint checks creator/role, retains progress, and cancels
	// the engine context before another step is started.
	r, err = apiPost("/v1/crew/runs/"+pyQuote(id, "")+"/stop", host.Obj{{Key: "scope", Value: scope()}, {Key: "expected_revision", Value: r["revision"]}}, 15*time.Second)
	if err != nil {
		return nil, apiErr(err)
	}
	view := runView(r)
	view["cancel_requested"] = true
	view["summary"] = strings.TrimSpace(pyStr(view["summary"]))
	return view, nil
}

// stopCallRun stops a $handle run. The server's stop endpoint serves FLOW runs
// only, so a $handle run is saved as stopped with its progress kept; the engine
// driving it reads the stopped run on its next save and ends there.
func stopCallRun(id string, r, st map[string]any) (map[string]any, error) {
	run := map[string]any{}
	for k, v := range st {
		run[k] = v
	}
	run["status"], run["waiting"] = "stopped", nil
	if strings.TrimSpace(pyStr(run["summary"])) == "" {
		run["summary"] = "사용자 요청으로 실행을 중단했어요"
	}
	body := host.Obj{{Key: "scope", Value: scope()}, {Key: "expected_revision", Value: r["revision"]}, {Key: "run", Value: run}}
	saved, err := apiPost("/v1/crew/runs/"+pyQuote(id, "")+"/progress", body, 15*time.Second)
	if err != nil {
		return nil, apiErr(err)
	}
	return runView(saved), nil
}
