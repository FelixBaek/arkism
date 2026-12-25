package crew

// Legacy direct expert/meeting helpers remain available to their existing callers.
// New @ calls use the common server FLOW lifecycle in runs.go, but for an expert on an
// agent-runner connection: that one is asked directly (requireFlowCapabilities).

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// atPart is the agent or team an "@handle" named, also when the server answers with the workflow wrapping it.
func atPart(res map[string]any) map[string]any {
	if part := obj(res["part"]); len(part) > 0 {
		return part
	}
	return obj(res["item"])
}

func callAt(handle, task string, wait float64, cwd string, resolver func(string) (map[string]any, error)) (map[string]any, error) {
	task = strings.TrimSpace(task)
	if task == "" {
		return nil, crewErr("할 일(task)이 비었어요")
	}
	if resolver == nil {
		resolver = resolveDefault
	}
	h := "@" + strings.TrimLeft(strings.TrimSpace(handle), "@")
	res, err := resolver(h)
	if err != nil {
		return nil, apiErr(err)
	}
	item := atPart(res)
	c := obj(item["crew"])
	task = inFolder(task, cwd)
	switch c["type"] {
	case "agent":
		return askExpert(h, task, wait, "")
	case "team":
		return holdMeeting(pyStr(item["id"]), task, wait)
	}
	return nil, crewErr(fmt.Sprintf("%s(이)라는 전문가나 팀을 찾지 못했어요", h))
}

// inFolder is the task with the caller's working folder, if it gave one.
func inFolder(task, cwd string) string {
	if cwd == "" {
		return task
	}
	return task + "\n\n작업 폴더: " + cwd
}

const askRunes = 20000 // the longest question the server takes (crewAssistPrompt)

// askExpert posts a try assist and waits for its answer; an expert that works by a workflow runs it (tryAgent).
// The same requestID asks once: a caller that lost the first answer gets the same question back.
func askExpert(handle, task string, wait float64, requestID string) (map[string]any, error) {
	if n := len([]rune(task)); n > askRunes { // the expert would answer a cut question as if it were the whole one
		return nil, crewErr(fmt.Sprintf("할 일이 너무 길어요. 지금 %d자인데 %d자까지 보낼 수 있어요", n, askRunes))
	}
	body := host.Obj{{Key: "scope", Value: scope()},
		{Key: "assist", Value: host.Obj{{Key: "kind", Value: "try"}, {Key: "expert", Value: handle}, {Key: "prompt", Value: task}}}}
	if requestID != "" {
		sum := sha256.Sum256([]byte(requestID))
		body = append(body, host.KV{Key: "request_id", Value: hex.EncodeToString(sum[:16])}) // the form this route takes
	}
	rec, err := apiPost("/v1/crew/assists", body, 15*time.Second)
	if err != nil {
		return nil, startErr(err)
	}
	id := pyStr(rec["id"])
	view, err := pollView(wait, rec, func() (map[string]any, error) {
		return apiGet("/v1/crew/assists/"+pyQuote(id, "")+"?"+scopeQuery(), 15*time.Second)
	}, func(r map[string]any) map[string]any { return assistView(id, r) })
	if err == nil {
		view["idempotency_supported"] = requestID != ""
	}
	return view, err
}

func assistView(id string, rec map[string]any) map[string]any {
	a := obj(rec["crew_assist"])
	status := map[string]string{"done": "succeeded", "failed": "failed"}[pyStr(a["status"])]
	summary := pyStr(getOr(a, "output", ""))
	if status == "failed" {
		summary = pyStr(getOr(a, "error", ""))
	} else if status == "" {
		status = "running"
	}
	return map[string]any{"run_id": id, "run_kind": "assist", "terminal": status != "running", "status": status, "summary": summary, "result": summary, "waiting": nil}
}

// holdMeeting asks for a meeting of the team on the task and waits for its conclusion.
func holdMeeting(teamID, task string, wait float64) (map[string]any, error) {
	title := strings.TrimSpace(strings.SplitN(task, "\n", 2)[0])
	rec, err := apiPost("/v1/crew/meetings", host.Obj{{Key: "scope", Value: scope()}, {Key: "meeting", Value: host.Obj{
		{Key: "team_id", Value: teamID}, {Key: "title", Value: clipRunes(title, 120)}, {Key: "topic", Value: clipRunes(task, 20000)},
		{Key: "trigger", Value: "call"}}}}, 15*time.Second)
	if err != nil {
		return nil, apiErr(err)
	}
	id := pyStr(rec["id"])
	return pollView(wait, rec, func() (map[string]any, error) {
		return apiGet("/v1/crew/meetings/"+pyQuote(id, "")+"?"+scopeQuery(), 15*time.Second)
	}, func(r map[string]any) map[string]any { return meetingView(id, obj(r["crew_meeting"])) })
}

func meetingView(id string, m map[string]any) map[string]any {
	status := map[string]string{"concluded": "succeeded", "no_conclusion": "partial", "stopped": "stopped", "failed": "failed",
		"waiting": "waiting"}[pyStr(m["status"])]
	if status == "" {
		status = "running"
	}
	c := obj(m["conclusion"])
	lines := []string{}
	if s := strings.TrimSpace(pyStr(getOr(c, "summary", ""))); s != "" {
		lines = append(lines, s)
	}
	for _, part := range [][2]string{{"decisions", "결정"}, {"todos", "할 일"}, {"open_questions", "남은 질문"}} {
		for _, x := range list(c[part[0]]) {
			lines = append(lines, part[1]+": "+pyStr(x))
		}
	}
	if m["status"] == "no_conclusion" && len(lines) == 0 {
		lines = append(lines, "회의가 결론 없이 끝났어요")
	}
	if status == "waiting" {
		// a budget hold: only a person may let it go on
		lines = append(lines, "팀 회의가 예산 승인을 기다려요 ("+pyStr(getOr(obj(m["waiting"]), "reason", ""))+
			"). 디스코드에서 연 회의는 그 대화의 버튼으로, 다른 회의는 API로 정해요: POST /v1/crew/meetings/"+id+"/decision")
	}
	if status == "failed" || status == "stopped" {
		lines = append(lines, "끝난 이유: "+pyStr(getOr(m, "ended_reason", "")))
	}
	summary := strings.Join(lines, "\n")
	return map[string]any{"run_id": id, "run_kind": "meeting", "terminal": in([]string{"succeeded", "failed", "stopped", "partial"}, status), "status": status, "summary": summary, "result": summary, "waiting": nil}
}

// pollView reads the record until its view leaves running or wait seconds pass, like waitRun.
func pollView(wait float64, rec map[string]any, get func() (map[string]any, error), view func(map[string]any) map[string]any) (map[string]any, error) {
	end := runClock() + max(0, wait)
	for {
		v := view(rec)
		if v["status"] != "running" || runClock() >= end {
			return v, nil
		}
		runSleep(min(runPoll, max(0, end-runClock())))
		var err error
		if rec, err = get(); err != nil {
			return nil, apiErr(err)
		}
	}
}
