package main

import (
	"net"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// An example that calls this server uses the port the server listens on when nobody chose another.
func TestGuidesCallTheDefaultPort(t *testing.T) {
	_, port, err := net.SplitHostPort(host.DefaultListen)
	if err != nil {
		t.Fatal(err)
	}
	call := regexp.MustCompile(`http://(?:127\.0\.0\.1|localhost):(\d+)/(?:v1/\w|app/|healthz|readyz|livez)|ArkismClient\([^)\n]*"http://127\.0\.0\.1:(\d+)"`)
	found := 0
	for _, pattern := range []string{"../../guide/*.md", "../../docs/guides/*.md", "../../sdk/*/README.md"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range call.FindAllStringSubmatch(string(raw), -1) {
				if found++; m[1]+m[2] != port {
					t.Errorf("%s calls %s, but the server listens on %s", filepath.Base(file), m[0], host.DefaultListen)
				}
			}
		}
	}
	if found == 0 {
		t.Fatal("no example found: the test looks for the wrong thing")
	}
}
