package crew

import (
	"context"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/host/capture"
)

// uncountedRun is a run on a CLI whose tool calls nobody can count: it is not started. One question on Antigravity
// (연결 시험, AI 도움) needs no tools and is asked.
func uncountedRun(observation *hostObservationCall, spec map[string]any, cli, model, effort, instructions, task string, timeout time.Duration, started time.Time) map[string]any {
	if cli == "agy" && truthy(spec["once"]) {
		return agyAnswer(observation, spec, model, effort, instructions, task, timeout, started)
	}
	if observation != nil {
		observation.begin()
		observation.notDispatched = true
	}
	why := "tool_call_count_unsupported"
	if refused, _ := host.AgyRefused(); refused && cli == "agy" {
		why = host.GeminiRefused
	}
	res := result(false, "", model, effort, cli, time.Time{}, why)
	res["tool_usage"] = toolUsage{Protocol: "crew-tool-calls-v1", Limit: toolCallCap, Complete: true, Enforcement: "not_dispatched"}
	return res
}

// agyAnswer asks the way memory work does: signed in or not started at all, the text on stdin, and nothing kept.
func agyAnswer(observation *hostObservationCall, spec map[string]any, model, effort, instructions, task string, timeout time.Duration, started time.Time) map[string]any {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	observation.dispatched()
	observation.incomplete()
	out, err := capture.RoleAnswer(ctx, instructions, task, model, sOr(spec["via"]),
		`{"type":"object","additionalProperties":false,"required":["answer"],"properties":{"answer":{"type":"string"}}}`)
	text, errText := strings.TrimSpace(sOr(out["answer"])), ""
	if err != nil {
		errText = agyError(err.Error())
	} else if text == "" {
		errText = "empty"
	}
	res := result(errText == "", text, model, effort, "agy", started, errText)
	res["tool_usage"] = toolUsage{Protocol: "crew-tool-calls-v1", Limit: toolCallCap, Complete: true, Enforcement: "tool_free"}
	return res
}

// agyError says why Antigravity gave no answer.
func agyError(code string) string {
	exe := host.Bin("ARKISM_AGY_BIN", "agy")
	switch {
	case code == "extractor_region":
		return host.GeminiRefused
	case code == "extractor_missing":
		return "cli_not_found"
	case code == "TimeoutExpired":
		return "timeout"
	case code == "extractor_no_json":
		return "empty"
	case !strings.HasPrefix(code, "extractor_exit_"):
		return code
	case !host.AgySignedIn(exe, host.Home):
		return "Antigravity에 로그인되어 있지 않아요. 터미널에서 agy login을 실행하세요."
	}
	return "Antigravity가 답하지 않았어요. 사용 한도와 인터넷 연결을 확인해 주세요."
}
