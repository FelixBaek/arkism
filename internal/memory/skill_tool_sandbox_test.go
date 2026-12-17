package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func runToolForTest(t *testing.T, module []byte, input string, limits skillToolLimits) (string, *skillToolError) {
	t.Helper()
	out, err := runSkillTool(context.Background(), module, map[string]string{"tools/data.txt": "bundle file\n"}, []byte(input), limits)
	if err == nil {
		return string(out), nil
	}
	var failed *skillToolError
	if !errors.As(err, &failed) {
		t.Fatalf("not a guest failure: %v", err)
	}
	return "", failed
}

func TestSkillToolSandboxRunsJSON(t *testing.T) {
	out, failed := runToolForTest(t, echoModule(), `{"value": [1, 2, "한국어"]}`, defaultSkillToolLimits())
	if failed != nil || out != `{"value": [1, 2, "한국어"]}` {
		t.Fatalf("echo: %q %v", out, failed)
	}
	if _, failed = runToolForTest(t, echoModule(), `not json`, defaultSkillToolLimits()); failed == nil || failed.Code != "invalid_output" {
		t.Fatalf("non-JSON output accepted: %v", failed)
	}
	if _, failed = runToolForTest(t, echoModule(), strings.Repeat(" ", skillToolInputMax+1), defaultSkillToolLimits()); failed == nil || failed.Code != "input_too_large" {
		t.Fatalf("oversized input: %v", failed)
	}
	if _, failed = runToolForTest(t, []byte("\x00asm\x01\x00\x00\x00garbage"), `{}`, defaultSkillToolLimits()); failed == nil || failed.Code != "invalid_module" {
		t.Fatalf("broken module: %v", failed)
	}
}

func TestSkillToolSandboxOutputCap(t *testing.T) {
	w := &cappedWriter{max: 4}
	if n, err := w.Write([]byte("abcdef")); n != 6 || err != nil || !w.overflow || w.buf.String() != "abcd" {
		t.Fatalf("cap: %d %v %q", n, err, w.buf.String())
	}
	if _, err := skillToolOutput(w); err == nil || err.(*skillToolError).Code != "output_too_large" {
		t.Fatalf("overflow accepted: %v", err)
	}
}

func TestSkillToolSandboxTimeout(t *testing.T) {
	limits := defaultSkillToolLimits()
	limits.Timeout = 200 * time.Millisecond
	started := time.Now()
	_, failed := runToolForTest(t, loopModule(), `{}`, limits)
	if failed == nil || failed.Code != "timeout" {
		t.Fatalf("infinite loop: %v", failed)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("loop ran %s past its 200ms limit", elapsed)
	}
}

func TestSkillToolSandboxMemoryCap(t *testing.T) {
	if _, failed := runToolForTest(t, bigMemoryModule(), `{}`, defaultSkillToolLimits()); failed == nil || failed.Code != "memory_limit" {
		t.Fatalf("declared memory over the cap: %v", failed)
	}
	// Growing past the cap is refused (memory.grow gives -1): the module exits with 1.
	if _, failed := runToolForTest(t, growModule(), `{}`, defaultSkillToolLimits()); failed == nil || failed.Code != "exit_nonzero" || failed.ExitCode != 1 {
		t.Fatalf("memory.grow over the cap: %+v", failed)
	}
}

func TestSkillToolSandboxFileSystem(t *testing.T) {
	const writeRight = 1 << 6
	// Opening a bundle file read-only succeeds (errno 0); the tool then prints nothing.
	if _, failed := runToolForTest(t, openModule("tools/data.txt", 0, 0), `{}`, defaultSkillToolLimits()); failed == nil || failed.Code != "invalid_output" {
		t.Fatalf("bundle file not readable: %+v", failed)
	}
	for _, tc := range []struct {
		path           string
		oflags, rights int64
	}{
		{"../outside.txt", 0, 0},
		{"/etc/hosts", 0, 0},
		{"tools/../../outside.txt", 0, 0},
		{"missing.txt", 0, 0},
		{"new.txt", 1, writeRight}, // O_CREAT
	} {
		if _, failed := runToolForTest(t, openModule(tc.path, tc.oflags, tc.rights), `{}`, defaultSkillToolLimits()); failed == nil || failed.Code != "exit_nonzero" || failed.ExitCode == 0 {
			t.Fatalf("path_open %q oflags %d rights %d allowed: %+v", tc.path, tc.oflags, tc.rights, failed)
		}
	}
}

// The bundle mount is read-only: a descriptor opened for writing still cannot write.
func TestSkillToolSandboxReadOnlyBundle(t *testing.T) {
	const writeRight, fdAppend = 1 << 6, 1
	for _, tc := range []struct {
		path                    string
		oflags, rights, fdflags int64
	}{
		{"tools/data.txt", 0, writeRight, 0},
		{"tools/data.txt", 8, writeRight, 0}, // O_TRUNC
		{"tools/data.txt", 0, writeRight, fdAppend},
		{"new.txt", 1, writeRight, 0}, // O_CREAT
	} {
		_, err := runSkillTool(context.Background(), writeModule(tc.path, tc.oflags, tc.rights, tc.fdflags), map[string]string{"tools/data.txt": "bundle file\n"}, []byte(`{}`), defaultSkillToolLimits())
		var failed *skillToolError
		if !errors.As(err, &failed) || failed.Code != "exit_nonzero" || failed.ExitCode == 0 {
			t.Fatalf("write to %q (oflags %d fdflags %d) allowed: %v", tc.path, tc.oflags, tc.fdflags, err)
		}
	}
}

func TestSkillToolSandboxNetwork(t *testing.T) {
	// WASI preview1 has no connect; the only socket call works on preopened listeners and none exist.
	for _, fd := range []int64{3, 4, 10} {
		if _, failed := runToolForTest(t, socketModule(fd), `{}`, defaultSkillToolLimits()); failed == nil || failed.Code != "exit_nonzero" || failed.ExitCode == 0 {
			t.Fatalf("sock_accept(%d) allowed: %+v", fd, failed)
		}
	}
	// A host function outside WASI is never provided.
	if _, failed := runToolForTest(t, hostImportModule(), `{}`, defaultSkillToolLimits()); failed == nil || failed.Code != "import_denied" {
		t.Fatalf("host import resolved: %+v", failed)
	}
}
