package crew

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/host/capture"
)

// modelAnswer is one structured answer of the model CLI, billed as via, and what it used (nil when the call was recorded
// by itself). who starts the error names (judge_exit_1).
// The call runs in the capture state folder, made on the first run, so the CLI reads no project's rules.
func modelAnswer(who, model, via, system, schema, input string) (map[string]any, host.Obj, error) {
	if err := os.MkdirAll(host.CaptureState, 0o700); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Second)
	defer cancel()
	if host.ExtractorCLI(model) != "claude" {
		out, err := capture.RoleAnswer(ctx, system, input, model, via, schema)
		return out, nil, err
	}
	env, err := host.RoleEnviron(model, via)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, host.ClaudeBin, "-p", "--model", model, "--output-format", "json", "--system-prompt", system,
		"--tools", "", "--setting-sources", "", "--strict-mcp-config", "--no-session-persistence", "--json-schema", schema)
	cmd.Env, cmd.Dir, cmd.Stdin = env, host.CaptureState, strings.NewReader(input)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && ctx.Err() == nil {
			return nil, nil, fmt.Errorf("%s_exit_%d", who, exitCode(exit.ProcessState))
		}
		return nil, nil, err
	}
	v, err := host.Loads(out.String())
	if err != nil {
		return nil, nil, err
	}
	res := obj(v)
	so, ok := res["structured_output"].(map[string]any)
	if truthy(res["is_error"]) || !ok {
		return nil, nil, errors.New(who + "_no_json")
	}
	return so, cliUsage(res, model), nil
}

// cliUsage is what one `claude -p --output-format json` call used (host.CLIUsage).
func cliUsage(res map[string]any, requested string) host.Obj { return host.CLIUsage(res, requested) }

// withUsage appends a "usage" field to payload when the call reported any.
func withUsage(payload, usage host.Obj) host.Obj {
	if usage == nil {
		return payload
	}
	return append(payload, host.KV{Key: "usage", Value: usage})
}
