package host

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsCodexBinary(t *testing.T) {
	for _, layout := range []string{"nested", "hoisted"} {
		t.Run(layout, func(t *testing.T) {
			root := t.TempDir()
			shim := filepath.Join(root, "codex.cmd")
			if got := windowsCodexBinary(shim, "amd64"); got != shim {
				t.Fatalf("missing native package: %q", got)
			}
			packages := filepath.Join(root, "node_modules", "@openai")
			if layout == "nested" {
				packages = filepath.Join(packages, "codex", "node_modules", "@openai")
			}
			exe := filepath.Join(packages, "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc", "bin", "codex.exe")
			if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(exe, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if got := windowsCodexBinary(shim, "amd64"); got != exe {
				t.Fatalf("native executable: got %q, want %q", got, exe)
			}
		})
	}
}
