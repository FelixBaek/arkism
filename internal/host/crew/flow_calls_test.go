package crew

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFlowExpertAndTeamUseCommonRunAndStableRequest(t *testing.T) {
	for _, typ := range []string{"agent", "team"} {
		t.Run(typ, func(t *testing.T) {
			var posted map[string]any
			patch(t, &apiGet, func(path string, _ time.Duration) (map[string]any, error) {
				if !strings.Contains(path, "/v1/flow/capabilities/") {
					t.Fatal(path)
				}
				return map[string]any{"supported": true, "modes": []any{"once"}}, nil
			})
			patch(t, &apiPost, func(path string, body any, _ time.Duration) (map[string]any, error) {
				if path != "/v1/crew/runs" {
					t.Fatalf("new @ call used a legacy start: %s", path)
				}
				posted = obj(plain(t, body))
				rec := runRec("running", nil, nil, "", 1)
				obj(rec["crew_run"])["source_type"] = typ
				return rec, nil
			})
			view, err := startWorkflowRequest("@검토", "검토 요청", 0, "/work", "event-1", func(string) (map[string]any, error) {
				// An owned workflow is resolved and pinned by the server, not started
				// through a second assist with a separate 120-second lifetime.
				return atFixture(typ, "검토", map[string]any{"workflow": "private-flow"}), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			run := obj(posted["run"])
			if posted["request_id"] != "event-1" || run["crew_id"] != "id-검토" || run["invocation_mode"] != "flow" || len(obj(run["nodes"])) != 0 {
				t.Fatal(posted)
			}
			eq(t, loads(t, pyStr(run["input"])), map[string]any{"request": "검토 요청", "cwd": "/work"})
			if view["run_kind"] != "workflow" || view["source_type"] != typ || view["terminal"] != false || view["status"] != "running" || view["idempotency_supported"] != true {
				t.Fatal(view)
			}
		})
	}
}

func TestFlowExpertWaitKeepsSameRunPastLegacyAssistDeadline(t *testing.T) {
	now, starts, reads := 0.0, 0, 0
	patch(t, &runClock, func() float64 { return now })
	patch(t, &runSleep, func(seconds float64) { now += seconds })
	patch(t, &apiPost, func(path string, _ any, _ time.Duration) (map[string]any, error) {
		starts++
		if path != "/v1/crew/runs" {
			t.Fatal(path)
		}
		return runRec("running", nil, nil, "", 1), nil
	})
	patch(t, &apiGet, func(path string, _ time.Duration) (map[string]any, error) {
		if strings.Contains(path, "/v1/flow/capabilities/") {
			return map[string]any{"supported": true}, nil
		}
		reads++
		if !strings.HasPrefix(path, "/v1/crew/runs/run-1?") {
			t.Fatal(path)
		}
		if now < 130 {
			return runRec("running", nil, nil, "", 2), nil
		}
		return runRec("succeeded", nil, nil, "최종 검토", 3), nil
	})
	started, err := startWorkflowRequest("@검토", "오래 검토", 120, "", "event-2", func(string) (map[string]any, error) {
		return atFixture("agent", "검토", nil), nil
	})
	if err != nil || started["terminal"] != false || now != 120 {
		t.Fatal(started, err, now)
	}
	final, err := waitWorkflow(pyStr(started["run_id"]), pyStr(started["run_kind"]), 30)
	if err != nil || final["terminal"] != true || final["result"] != "최종 검토" || starts != 1 || reads < 2 {
		t.Fatal(final, err, starts, reads)
	}
}

func TestFlowTargetUsesCommonCancelAndWaitsForActualStop(t *testing.T) {
	rec := runRec("running", nil, nil, "", 4)
	obj(rec["crew_run"])["invocation_mode"] = "flow"
	patch(t, &apiGet, func(string, time.Duration) (map[string]any, error) { return rec, nil })
	patch(t, &apiPost, func(path string, body any, _ time.Duration) (map[string]any, error) {
		if path != "/v1/crew/runs/run-1/stop" || pyStr(obj(plain(t, body))["expected_revision"]) != "4" {
			t.Fatal(path, body)
		}
		obj(rec["crew_run"])["cancel_requested"] = true
		return rec, nil
	})
	requested, err := cancelWorkflow("run-1", "workflow")
	if err != nil || requested["terminal"] != false || requested["cancel_requested"] != true {
		t.Fatal(requested, err)
	}
	rec = runRec("stopped", nil, nil, "중단 확인", 5)
	stopped, err := waitWorkflow("run-1", "workflow", 0)
	if err != nil || stopped["terminal"] != true || stopped["status"] != "stopped" {
		t.Fatal(stopped, err)
	}
}

func TestDollarWorkflowCancelSavesTheRunAsStopped(t *testing.T) {
	rec := runRec("waiting", nil, nil, "", 3)
	obj(rec["crew_run"])["waiting"] = map[string]any{"node": "review", "kind": "approval"}
	patch(t, &apiGet, func(string, time.Duration) (map[string]any, error) { return rec, nil })
	posts := 0
	patch(t, &apiPost, func(path string, body any, _ time.Duration) (map[string]any, error) {
		posts++
		sent := obj(plain(t, body))
		run := obj(sent["run"])
		if path != "/v1/crew/runs/run-1/progress" || pyStr(sent["expected_revision"]) != "3" || run["status"] != "stopped" || run["waiting"] != nil || run["summary"] == "" {
			t.Fatal(path, body)
		}
		return runRec("stopped", nil, nil, pyStr(run["summary"]), 4), nil
	})
	stopped, err := cancelWorkflow("run-1", "workflow")
	if err != nil || posts != 1 || stopped["terminal"] != true || stopped["status"] != "stopped" {
		t.Fatal(stopped, err, posts)
	}
}

// What this tool cannot do is said with what can: the app has no page for these while its workflow screens are hidden.
func TestMeetingsAndQuestionsSayHowTheyAreStoppedAndDecided(t *testing.T) {
	for kind, want := range map[string]string{"meeting": "POST /v1/crew/meetings/m1/stop", "assist": "멈출 수 없어요"} {
		_, err := cancelWorkflow("m1", kind)
		if mustCrewErr(t, err, kind); !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "FLOW") {
			t.Error(kind, err)
		}
	}
	view := meetingView("m1", map[string]any{"status": "waiting", "waiting": map[string]any{"kind": "budget", "reason": "월 예산에 닿았어요"}})
	if s := pyStr(view["summary"]); !strings.Contains(s, "POST /v1/crew/meetings/m1/decision") || !strings.Contains(s, "월 예산에 닿았어요") || strings.Contains(s, "앱") {
		t.Error(s)
	}
}

func TestLegacyMeetingWithoutConclusionIsPartial(t *testing.T) {
	view := meetingView("meeting-1", map[string]any{"status": "no_conclusion", "conclusion": map[string]any{"open_questions": []any{"미해결 사항"}}})
	if view["status"] != "partial" || view["terminal"] != true || view["result"] != "남은 질문: 미해결 사항" {
		t.Fatal(view)
	}
}

func TestFlowUnsupportedRoleSettingsRefuseBeforeStarting(t *testing.T) {
	patch(t, &apiPost, func(string, any, time.Duration) (map[string]any, error) {
		t.Fatal("unsupported role must not start or fall back to an assist")
		return nil, nil
	})
	patch(t, &apiGet, func(path string, _ time.Duration) (map[string]any, error) {
		if !strings.Contains(path, "/v1/flow/capabilities/") {
			t.Fatal(path)
		}
		return map[string]any{"supported": false, "unsupported": []any{"tools", "temperature"}}, nil
	})
	_, err := startWorkflowRequest("@검토", "검토 요청", 0, "", "event-3", func(string) (map[string]any, error) {
		return atFixture("agent", "검토", nil), nil
	})
	if err == nil || !strings.Contains(err.Error(), "tools, temperature") {
		t.Fatal(err)
	}
}

// The FLOW path cannot use an agent-runner connection. A direct question to the expert can, and only there: the
// call takes that way instead of a refusal, unless something else is unsupported too. A workflow made from the expert
// is the same question only as long as nobody has added to it.
func TestAtCallOfAnExpertOnAConnectionAsksTheExpert(t *testing.T) {
	expert := func(extra map[string]any) map[string]any { return atFixture("agent", "검토", extra) }
	oneStep := map[string]any{"graph": map[string]any{"nodes": []any{map[string]any{"id": "work"}}}}
	// converted is what the server answers for an expert after `arkism crew convert` and the changes a person made.
	converted := func(change func(flow map[string]any, steps []any)) map[string]any {
		part := obj(expert(nil)["item"])
		flow := loads(t, dumpLine(wrapperCrew(pyStr(part["id"]), obj(part["crew"]))))
		change(flow, list(obj(flow["graph"])["nodes"]))
		return map[string]any{"item": map[string]any{"id": "wrapper", "revision": json.Number("2"), "crew": flow}, "part": part}
	}
	addStep := func(flow map[string]any, step map[string]any, edges ...any) {
		g := obj(flow["graph"])
		g["nodes"], g["edges"] = append(list(g["nodes"]), step), edges
	}
	line := func(from, to string) any { return map[string]any{"from": from, "to": to} }
	for name, c := range map[string]struct {
		resolved    map[string]any
		unsupported []any
		asks        bool
	}{
		"expert":           {expert(nil), []any{"id-검토:backend"}, true},
		"converted expert": {converted(func(map[string]any, []any) {}), []any{"id-검토:backend"}, true},
		"converted, only its looks changed": {converted(func(flow map[string]any, steps []any) {
			flow["name"], flow["category"], obj(steps[1])["title"], obj(steps[1])["x"] = "새 이름", "검토", "읽기", json.Number("90")
		}), []any{"id-검토:backend"}, true},
		"converted, then an approval added": {converted(func(flow map[string]any, _ []any) {
			addStep(flow, map[string]any{"id": "ok", "type": "approval"}, line("start", "work"), line("work", "ok"), line("ok", "end"))
		}), []any{"id-검토:backend"}, false},
		"converted, another goal": {converted(func(_ map[string]any, steps []any) { obj(obj(steps[1])["config"])["goal"] = "표로 정리: {{input}}" }), []any{"id-검토:backend"}, false},
		"converted, a text at the end": {converted(func(_ map[string]any, steps []any) {
			obj(steps[2])["config"] = map[string]any{"summary": "검토 결과: {{in}}"}
		}), []any{"id-검토:backend"}, false},
		"converted, a line taken out": {converted(func(flow map[string]any, _ []any) { obj(flow["graph"])["edges"] = []any{line("start", "work")} }), []any{"id-검토:backend"}, false},
		"converted, a time limit":     {converted(func(flow map[string]any, _ []any) { flow["limits"] = map[string]any{"max_minutes": json.Number("5")} }), []any{"id-검토:backend"}, false},
		"expert with tools":           {expert(nil), []any{"id-검토:backend", "id-검토:tools"}, false},
		"expert that has a workflow":  {expert(map[string]any{"workflow": "$검토흐름"}), []any{"id-검토:backend"}, false},
		"team with such a member":     {atFixture("team", "검토", nil), []any{"id-다른이:backend"}, false},
		"workflow with such a step":   {atFixture("workflow", "검토", oneStep), []any{"id-다른이:backend"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var posts []post
			patch(t, &apiPost, func(path string, body any, _ time.Duration) (map[string]any, error) {
				posts = append(posts, post{path, plain(t, body)})
				return map[string]any{"id": "assist-1", "crew_assist": map[string]any{"status": "pending"}}, nil
			})
			patch(t, &apiGet, func(path string, _ time.Duration) (map[string]any, error) {
				if strings.Contains(path, "/v1/flow/capabilities/") {
					return map[string]any{"supported": false, "unsupported": c.unsupported}, nil
				}
				if !strings.HasPrefix(path, "/v1/crew/assists/assist-1?") {
					t.Fatal(path)
				}
				return map[string]any{"id": "assist-1", "crew_assist": map[string]any{"status": "done", "output": "검토 끝"}}, nil
			})
			ask := func() (map[string]any, error) {
				return startWorkflowRequest("@검토", "검토 요청", 0, "/work", "event-4", func(string) (map[string]any, error) { return c.resolved, nil })
			}
			view, err := ask()
			if !c.asks {
				if err == nil || !strings.Contains(err.Error(), "backend") || len(posts) != 0 {
					t.Fatal("started", posts, view, err)
				}
				if flow := obj(obj(c.resolved["item"])["crew"])["type"] == "workflow"; strings.Contains(err.Error(), "$검토처럼") != flow {
					t.Fatal("the way that works is not named", err)
				}
				return
			}
			if err != nil || view["run_kind"] != "assist" || view["terminal"] != false || view["idempotency_supported"] != true {
				t.Fatal(view, err)
			}
			if _, err := ask(); err != nil { // the caller lost the first answer
				t.Fatal(err)
			}
			first, again := obj(posts[0].body), obj(posts[1].body)
			eq(t, first["assist"], map[string]any{"kind": "try", "expert": "@검토", "prompt": "검토 요청\n\n작업 폴더: /work"})
			if id := pyStr(first["request_id"]); posts[0].path != "/v1/crew/assists" || len(id) != 32 || again["request_id"] != id {
				t.Fatal("not one question", posts)
			}
			final, err := waitWorkflow(pyStr(view["run_id"]), pyStr(view["run_kind"]), 0)
			if err != nil || final["terminal"] != true || final["result"] != "검토 끝" {
				t.Fatal(final, err)
			}
		})
	}
}

// A question longer than the server takes is refused: an answer to the first part of it would look like a whole one.
func TestAnOverlongQuestionToAnExpertIsNotCut(t *testing.T) {
	var asked []string
	patch(t, &apiPost, func(_ string, body any, _ time.Duration) (map[string]any, error) {
		asked = append(asked, pyStr(obj(obj(plain(t, body))["assist"])["prompt"]))
		return map[string]any{"id": "assist-1", "crew_assist": map[string]any{"status": "pending"}}, nil
	})
	patch(t, &apiGet, func(string, time.Duration) (map[string]any, error) {
		return map[string]any{"supported": false, "unsupported": []any{"id-검토:backend"}}, nil
	})
	ask := func(task string) error {
		_, err := startWorkflowRequest("@검토", task, 0, "", "event-5", func(string) (map[string]any, error) { return atFixture("agent", "검토", nil), nil })
		return err
	}
	long := strings.Repeat("가", 20000)
	if err := ask(long); err != nil || len(asked) != 1 || asked[0] != long {
		t.Fatal("the longest question the server takes", err)
	}
	if err := ask(long + "나"); err == nil || !strings.Contains(err.Error(), "20001자") || len(asked) != 1 {
		t.Fatal("a longer one was cut and asked", err)
	}
}

func TestFlowChildApprovalRetainsParentDecisionIdentity(t *testing.T) {
	waiting := map[string]any{"node_id": "delegate", "kind": "child", "child_run_id": "child-1", "child_kind": "workflow", "child_revision": 3, "decision_kind": "approval", "question": "진행할까요?"}
	rec := runRec("waiting", waiting, nil, "", 7)
	view, err := waitRun("run-1", 600, rec)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, plain(t, view["waiting"]), waiting)
	patch(t, &apiGet, func(path string, _ time.Duration) (map[string]any, error) {
		if !strings.HasPrefix(path, "/v1/crew/runs/run-1?") {
			t.Fatal(path)
		}
		return rec, nil
	})
	patch(t, &apiPost, func(path string, body any, _ time.Duration) (map[string]any, error) {
		data := obj(plain(t, body))
		if path != "/v1/crew/runs/run-1/decision" || data["node_id"] != "delegate" || pyStr(data["expected_revision"]) != "7" || data["approve"] != true {
			t.Fatal(path, data)
		}
		return runRec("running", nil, nil, "", 8), nil
	})
	view, err = decideRun("run-1", true, "사람이 진행 승인", 0)
	if err != nil || view["terminal"] != false || view["run_id"] != "run-1" {
		t.Fatal(view, err)
	}
}
