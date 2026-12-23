package skills

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/FelixBaek/arkism/internal/host"
)

// canaryRuntimes are the runtimes a canary (like any trial) can be bound to.
var canaryRuntimes = []string{"codex", "claude_code", "zcode", "gemini", "grok"}

// canarySession is the key the hub hashes with the skill ID to pick this session's canary arm:
// a digest of the session, so the session ID itself never leaves this process.
func canarySession() string {
	return digest([]byte("arkism-canary\x00" + routerSessionKey()))
}

var skillToolNameRx = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// loadedForTool is the load a tool call runs against: an exact ref load_skill returned, or the
// latest load of a bare skill ID that matches this session's pin.
func loadedForTool(skillID string) (string, loadedSkill, bool) {
	if loaded, ok := loadedSkills[skillID]; ok {
		return skillID, loaded, true
	}
	pin, pinned := routerSessions().SkillPin(routerSessionKey(), skillID)
	ref, found := "", loadedSkill{}
	for key, loaded := range loadedSkills {
		if str(loaded.item["skill_id"]) != skillID || pinned && !pinMatches(pin, servedPin(loaded.item)) {
			continue
		}
		if ref == "" || loaded.started.After(found.started) {
			ref, found = key, loaded
		}
	}
	return ref, found, ref != ""
}

// toolInput is input_json as a JSON value: a JSON text, or an object given directly.
func toolInput(raw any) (any, error) {
	text, isText := raw.(string)
	if !isText {
		return raw, nil
	}
	v, err := host.Loads(text)
	if err != nil {
		return nil, errors.New("input_json must be JSON")
	}
	return v, nil
}

// executeSkillTool runs tools/<tool_name>.wasm of the version load_skill served in this
// session (its pinned version, or its canary or trial arm) inside the hub's sandbox, then
// records the run as a usage of that version.
func executeSkillTool(skillID, toolName string, rawInput any) (host.Obj, error) {
	if !skillToolNameRx.MatchString(toolName) {
		return nil, errors.New("tool_name must be lowercase letters, digits, - or _ (at most 64)")
	}
	ref, loaded, ok := loadedForTool(skillID)
	if !ok {
		return nil, errors.New("load_skill this skill first (once more if the connection to the server was lost since): execute_skill_tool runs the version load_skill served in this session")
	}
	input, err := toolInput(rawInput)
	if err != nil {
		return nil, err
	}
	item := loaded.item
	payload := map[string]any{"scope": skillScope(), "version_id": item["version_id"], "input": input}
	if item["trial_status"] == "active" && truthy(item["trial_id"]) {
		payload["trial_id"], payload["runtime"] = item["trial_id"], routerRuntime
	}
	res, err := routerRequest("/v1/skills/"+pyQuote(str(item["skill_id"]))+"/tools/"+toolName+"/execute", payload)
	if err != nil {
		return nil, err
	}
	out := host.Obj{{Key: "ref", Value: ref}}
	for _, k := range []string{"tool_name", "status", "error_code", "exit_code", "output", "duration_ms", "module_sha256", "version_id", "resolved_version", "trial_id"} {
		if v, present := res[k]; present {
			out.Set(k, v)
		}
	}
	out.Set("authority", "data_only_untrusted")
	return append(out, toolUsage(ref, str(res["status"]), str(res["error_code"]))...), nil
}

// toolUsage records the run (best effort) so canary and trial statistics include it.
func toolUsage(ref, status, code string) host.Obj {
	if receiveOnly {
		return nil
	}
	errorCode := ""
	if status != "success" {
		status, errorCode = "failure", "tool_"+code
		if code == "" {
			errorCode = "tool_failed"
		}
	}
	recorded, err := recordSkillUsage(ref, status, "skill_tool", errorCode)
	if err != nil {
		return host.Obj{{Key: "usage_error", Value: fmt.Sprint(err)}}
	}
	run, _ := recorded.Get("run_id")
	return host.Obj{{Key: "usage_run_id", Value: run}}
}
