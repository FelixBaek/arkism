package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing/fstest"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

// Skill tools are WASI command modules run inside the server with pure-Go wazero (no CGO).
// The guest gets only what is listed here: stdin (the input JSON), stdout (the output JSON),
// a read-only /bundle directory holding that version's stored text files, and the WASI
// preview1 functions. No host function reaches the network, the real file system, the
// environment, the wall clock or a real random source.
const (
	skillToolTimeout     = 5 * time.Second
	skillToolMemoryPages = 1024 // 64 KiB pages: 64 MiB
	skillToolInputMax    = 64 << 10
	skillToolOutputMax   = 256 << 10
	skillToolBundleMount = "/bundle"
)

// skillToolError is a failure of the guest, not of the request: it is reported as a run
// outcome with a fixed code, never with guest output.
type skillToolError struct {
	Code     string
	ExitCode uint32
}

func (e *skillToolError) Error() string {
	if e.Code == "exit_nonzero" {
		return fmt.Sprintf("skill tool %s (%d)", e.Code, e.ExitCode)
	}
	return "skill tool " + e.Code
}

type skillToolLimits struct {
	Timeout     time.Duration
	MemoryPages uint32
}

func defaultSkillToolLimits() skillToolLimits {
	return skillToolLimits{Timeout: skillToolTimeout, MemoryPages: skillToolMemoryPages}
}

// cappedWriter keeps at most max bytes and remembers that more were written.
type cappedWriter struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); len(p) > room {
		w.overflow = true
		w.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return w.buf.Write(p)
}

// skillToolFS is the read-only bundle view: path -> text content.
func skillToolFS(files map[string]string) fstest.MapFS {
	view := fstest.MapFS{}
	for name, content := range files {
		view[name] = &fstest.MapFile{Data: []byte(content), Mode: 0o444}
	}
	return view
}

// runSkillTool runs one WASI command module with input on stdin and returns its stdout,
// which must be one JSON value.
func runSkillTool(ctx context.Context, module []byte, files map[string]string, input []byte, limits skillToolLimits) (json.RawMessage, error) {
	if len(input) > skillToolInputMax {
		return nil, &skillToolError{Code: "input_too_large"}
	}
	ctx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()
	runtime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(limits.MemoryPages))
	defer runtime.Close(context.Background())
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, runtime); err != nil {
		return nil, err
	}
	compiled, err := runtime.CompileModule(ctx, module)
	if err != nil {
		return nil, skillToolCompileError(ctx, err)
	}
	stdout := &cappedWriter{max: skillToolOutputMax}
	config := wazero.NewModuleConfig().WithName("").WithArgs("skill-tool").
		WithStdin(bytes.NewReader(input)).WithStdout(stdout).WithStderr(io.Discard).
		WithFSConfig(wazero.NewFSConfig().WithFSMount(skillToolFS(files), skillToolBundleMount))
	instance, err := runtime.InstantiateModule(ctx, compiled, config)
	if instance != nil {
		defer instance.Close(context.Background())
	}
	if err != nil {
		return nil, skillToolRunError(ctx, err)
	}
	return skillToolOutput(stdout)
}

func skillToolCompileError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return &skillToolError{Code: "timeout"}
	}
	if strings.Contains(err.Error(), "memory") {
		return &skillToolError{Code: "memory_limit"}
	}
	return &skillToolError{Code: "invalid_module"}
}

func skillToolRunError(ctx context.Context, err error) error {
	var exit *sys.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case sys.ExitCodeDeadlineExceeded, sys.ExitCodeContextCanceled:
			return &skillToolError{Code: "timeout"}
		}
		return &skillToolError{Code: "exit_nonzero", ExitCode: exit.ExitCode()}
	}
	if ctx.Err() != nil {
		return &skillToolError{Code: "timeout"}
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "memory"):
		return &skillToolError{Code: "memory_limit"}
	case strings.Contains(msg, "import") || strings.Contains(msg, "not instantiated"):
		return &skillToolError{Code: "import_denied"}
	}
	return &skillToolError{Code: "trap"}
}

func skillToolOutput(stdout *cappedWriter) (json.RawMessage, error) {
	if stdout.overflow {
		return nil, &skillToolError{Code: "output_too_large"}
	}
	out := bytes.TrimSpace(stdout.buf.Bytes())
	if len(out) == 0 || !json.Valid(out) {
		return nil, &skillToolError{Code: "invalid_output"}
	}
	return json.RawMessage(bytes.Clone(out)), nil
}
