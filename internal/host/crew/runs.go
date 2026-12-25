package crew

// Workflow runs ($이름 호출). A call starts a run the way the desktop does, with the owner token: the host engine
// picks it up within ten seconds, and a person's decision on an approval goes through the same API.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// apiGet and apiPost call Arkism with the owner token (fakes in tests).
var (
	apiGet  = host.Get
	apiPost = host.Post
	// runSleep and runClock pace waitRun (fakes in tests); runClock is seconds on a monotonic clock.
	runSleep = func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) }
	runClock = func() float64 { return float64(time.Since(processStart)) / float64(time.Second) }
)

var processStart = time.Now()

const runPoll = 2.0

var handleKey = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,40}$`)

// resolve is {item, members, leader_models} for $handle, or nil when no live workflow has it.
func resolve(handle string, timeout time.Duration) (map[string]any, error) {
	h := strings.TrimSpace(handle)
	key := strings.ReplaceAll(strings.TrimLeft(strings.TrimPrefix(h, "@"), "$"), " ", "")
	if !handleKey.MatchString(key) {
		return nil, nil
	}
	if strings.HasPrefix(h, "@") {
		key = "@" + key // preserve the shared expert/team/workflow alias namespace
	}
	res, err := apiGet("/v1/crew/resolve?"+scopeQuery("handle", key), timeout)
	if code := host.HTTPCode(err); code == 400 || code == 404 {
		return nil, nil
	}
	return res, err
}

func resolveDefault(handle string) (map[string]any, error) { return resolve(handle, 8*time.Second) }

// listCrew is the workflows that can be called by $handle (handle bare) and the experts and teams called by
// @handle (handle with the "@"). A workflow is one row: aliases holds the @handle that starts it in FLOW, and
// deep_alias the @handle that starts its deep research. A name an expert, a team or a workflow owns is not an alias.
func listCrew(timeout time.Duration) ([]map[string]any, error) {
	page, err := apiGet("/v1/crew?"+scopeQuery(), timeout)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	items := list(getOr(page, "items", []any{}))
	owned, atNames := crewCallNames(items)
	for _, r := range items {
		c := obj(obj(r)["crew"])
		if c["type"] == "workflow" && truthy(c["handle"]) && !owned[pyStr(c["handle"])] {
			row := map[string]any{"handle": c["handle"], "type": "workflow", "name": getOr(c, "name", ""),
				"role": getOr(c, "role", ""), "category": getOr(c, "category", ""), "trigger": getOr(obj(c["trigger"]), "kind", ""),
				"enabled": truthy(c["enabled"]), "steps": len(list(obj(c["graph"])["nodes"]))}
			if !atNames[pyStr(c["handle"])] {
				row["aliases"] = []any{"@" + pyStr(c["handle"])}
			}
			if deep := pyStr(getOr(obj(c["research"]), "deep_alias", "")); deep != "" && !atNames[deep] && !atNames["workflow:"+deep] {
				row["deep_alias"] = "@" + deep
			}
			out = append(out, row)
		}
	}
	for _, r := range items {
		c := obj(obj(r)["crew"])
		if (c["type"] == "agent" || c["type"] == "team") && truthy(c["handle"]) {
			out = append(out, map[string]any{"handle": "@" + pyStr(c["handle"]), "type": c["type"], "name": getOr(c, "name", ""),
				"role": getOr(c, "role", ""), "category": getOr(c, "category", ""), "trigger": "", "enabled": true, "steps": 0})
		}
	}
	return out, nil
}

// crewCallNames reserves real handles before exposing workflow aliases.
func crewCallNames(items []any) (map[string]bool, map[string]bool) {
	owned := map[string]bool{} // workflows an agent works by are called through that agent, not by $
	atNames := map[string]bool{}
	for _, r := range items {
		c := obj(obj(r)["crew"])
		if c["type"] == "agent" || c["type"] == "team" {
			atNames[pyStr(c["handle"])] = true
		}
		if c["type"] == "workflow" {
			atNames["workflow:"+pyStr(c["handle"])] = true
		}
		if c := obj(obj(r)["crew"]); c["type"] == "agent" && truthy(c["workflow"]) {
			owned[strings.TrimPrefix(pyStr(c["workflow"]), "$")] = true
		}
	}
	return owned, atNames
}

// crewHandles is every handle a listed row can be called by.
func crewHandles(row map[string]any) []string {
	out := []string{pyStr(row["handle"])}
	for _, alias := range list(row["aliases"]) {
		out = append(out, pyStr(alias))
	}
	if deep := pyStr(getOr(row, "deep_alias", "")); deep != "" {
		out = append(out, deep)
	}
	return out
}

var crewOrder = []string{"handle", "aliases", "deep_alias", "type", "name", "role", "category", "trigger", "enabled", "steps"}

var apiRefused = map[int]string{400: "요청이 올바르지 않아요", 403: "권한이 없어요", 404: "찾지 못했어요", 409: "그사이 실행이 바뀌었어요. 다시 해 주세요"}

// apiErr turns an Arkism failure into a Korean refusal.
func apiErr(err error) error {
	if err == nil {
		return nil
	}
	if code := host.HTTPCode(err); code != 0 {
		if msg, ok := apiRefused[code]; ok {
			return crewErr(msg)
		}
		return crewErr(fmt.Sprintf("Arkism이 거절했어요 (http %d)", code))
	}
	return crewErr("Arkism에 연결하지 못했어요")
}

// startErr is apiErr for a start: a request_id that another run already has is told as such.
func startErr(err error) error {
	if host.HTTPCode(err) == http.StatusConflict && strings.HasPrefix(refusalDetail(err), "request_id: ") {
		return crewErr("이 request_id는 다른 실행에 이미 썼어요. 새 실행이면 새 request_id를 보내 주세요")
	}
	return apiErr(err)
}

// refusalDetail is the reason the server gave with a refusal, "" without one.
func refusalDetail(err error) string {
	var answer struct{ Detail string }
	if failed := (*host.HTTPError)(nil); errors.As(err, &failed) {
		_ = json.Unmarshal(failed.Body, &answer) // no JSON body, no reason
	}
	return answer.Detail
}

// runView is {run_id, status, summary, waiting}: waiting is {node_id, question} while an approval waits for a person.
func runView(rec map[string]any) map[string]any {
	st := obj(rec["crew_run"])
	status := pyStr(st["status"])
	view := map[string]any{"run_id": getOr(rec, "id", ""), "run_kind": "workflow", "terminal": in([]string{"succeeded", "failed", "stopped"}, status), "status": getOr(st, "status", ""), "summary": getOr(st, "summary", ""), "result": workflowResult(st), "waiting": runDecisionWait(st), "cancel_requested": truthy(st["cancel_requested"])}
	if typ := pyStr(getOr(st, "source_type", "")); typ != "" {
		view["source_type"] = typ
	}
	return view
}

var viewOrder = []string{"run_id", "run_kind", "terminal", "status", "summary", "result", "waiting"}

var runIDRe = regexp.MustCompile(`^[\p{L}\p{N}_.:-]{1,256}$`)

func getRun(runID string) (map[string]any, error) {
	if !runIDRe.MatchString(runID) {
		return nil, crewErr("실행 id가 올바르지 않아요")
	}
	rec, err := apiGet("/v1/crew/runs/"+pyQuote(runID, "/")+"?"+scopeQuery(), 15*time.Second)
	return rec, apiErr(err)
}

// waitRun polls until the run ends, an approval waits for a person, or wait seconds pass; it returns runView.
func waitRun(runID string, wait float64, rec map[string]any) (map[string]any, error) {
	end := runClock() + max(0, wait)
	if rec == nil {
		var err error
		if rec, err = getRun(runID); err != nil {
			return nil, err
		}
	}
	for {
		view := runView(rec)
		if in([]string{"succeeded", "failed", "stopped"}, pyStr(view["status"])) || view["waiting"] != nil || runClock() >= end {
			return view, nil
		}
		runSleep(min(runPoll, max(0, end-runClock())))
		var err error
		if rec, err = getRun(runID); err != nil {
			return nil, err
		}
	}
}

// startWorkflow starts the workflow $handle with input {"request": task} (and "cwd" when given) and waits up to wait seconds.
// An @handle starts the server-compiled FLOW for an expert, team or workflow.
func startWorkflow(handle, task string, wait float64, cwd string, resolver func(string) (map[string]any, error)) (map[string]any, error) {
	return startWorkflowRequest(handle, task, wait, cwd, "", resolver)
}

func startWorkflowRequest(handle, task string, wait float64, cwd, requestID string, resolver func(string) (map[string]any, error)) (map[string]any, error) {
	flow := strings.HasPrefix(strings.TrimSpace(handle), "@")
	return startWorkflowAsRequest("call", handle, task, wait, cwd, requestID, flow, resolver)
}

// startWorkflowAs is startWorkflow with the run's trigger: "agent" when the agent that owns the workflow starts it.
func startWorkflowAs(trigger, handle, task string, wait float64, cwd string, resolver func(string) (map[string]any, error)) (map[string]any, error) {
	return startWorkflowAsRequest(trigger, handle, task, wait, cwd, "", false, resolver)
}

func startWorkflowAsRequest(trigger, handle, task string, wait float64, cwd, requestID string, flow bool, resolver func(string) (map[string]any, error)) (map[string]any, error) {
	if strings.TrimSpace(task) == "" {
		return nil, crewErr("할 일(task)이 비었어요")
	}
	if resolver == nil {
		resolver = resolveDefault
	}
	res, err := resolver(handle)
	if err != nil {
		return nil, err
	}
	item := obj(res["item"])
	c := obj(item["crew"])
	nodes, err := startRunNodes(c, handle, flow)
	if err != nil {
		return nil, err
	}
	if flow {
		direct, err := requireFlowCapabilities(pyStr(item["id"]), atPart(res))
		if err != nil {
			return nil, err
		}
		if direct {
			return askExpert("@"+strings.TrimLeft(strings.TrimSpace(handle), "@"), inFolder(strings.TrimSpace(task), cwd), wait, requestID)
		}
	}
	input := host.Obj{{Key: "request", Value: strings.TrimSpace(task)}}
	if cwd != "" {
		input = append(input, host.KV{Key: "cwd", Value: cwd})
	}
	run := host.Obj{{Key: "crew_id", Value: item["id"]}, {Key: "crew_revision", Value: item["revision"]}, {Key: "trigger", Value: trigger},
		{Key: "status", Value: "running"}, {Key: "input", Value: dumpLine(input)}, {Key: "nodes", Value: nodes}}
	if flow {
		run = append(run, host.KV{Key: "invocation_mode", Value: "flow"})
		if mode := pyStr(getOr(res, "mode", "")); mode != "" {
			run = append(run, host.KV{Key: "research_mode", Value: mode})
		}
	}
	body := host.Obj{{Key: "scope", Value: scope()}, {Key: "run", Value: run}}
	if requestID != "" {
		body = append(body, host.KV{Key: "request_id", Value: requestID})
	}
	rec, err := apiPost("/v1/crew/runs", body, 15*time.Second)
	if err != nil {
		return nil, startErr(err)
	}
	view, err := waitRun(pyStr(rec["id"]), wait, rec)
	if err == nil && flow {
		view["idempotency_supported"] = requestID != ""
	}
	return view, err
}

// decideRun answers the approval the run waits on, then waits like startWorkflow.
func decideRun(runID string, approve bool, note string, wait float64) (map[string]any, error) {
	rec, err := getRun(runID)
	if err != nil {
		return nil, err
	}
	asked, ok := runView(rec)["waiting"].(host.Obj)
	if !ok {
		return nil, crewErr("이 실행은 지금 승인을 기다리지 않아요")
	}
	nodeID, _ := asked.Get("node_id")
	body := host.Obj{{Key: "scope", Value: scope()}, {Key: "expected_revision", Value: rec["revision"]}, {Key: "node_id", Value: nodeID},
		{Key: "approve", Value: approve}}
	if note != "" {
		body = append(body, host.KV{Key: "note", Value: note})
	}
	rec, err = apiPost("/v1/crew/runs/"+pyQuote(runID, "/")+"/decision", body, 15*time.Second)
	if host.HTTPCode(err) == http.StatusForbidden {
		if strings.HasPrefix(refusalDetail(err), "role: ") {
			return nil, crewErr("승인과 거절은 사람만 할 수 있어요. 에이전트 연결로는 정할 수 없으니, 사용자에게 Arkism 서버의 터미널에서 `" +
				host.DecideCommand(runID, true) + "`(거절은 --reject)를 실행해 달라고 알려 주세요")
		}
		return nil, crewErr("이 토큰에는 이 실행을 승인하거나 거절할 권한이 없어요. 권한이 있는 사람의 토큰으로 연결해 주세요")
	}
	if err != nil {
		return nil, apiErr(err)
	}
	return waitRun(runID, wait, rec)
}
