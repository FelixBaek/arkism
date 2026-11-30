//go:build !windows

package skills

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInstalledPluginProcess(t *testing.T) {
	old := codexBin
	t.Cleanup(func() { codexBin = old })
	t.Setenv("ARKISM_TEST_INVENTORY_PRIVATE", "never-forward")
	for _, tc := range []struct {
		name, script string
		count        int
		unsupported  bool
	}{
		{"success", `test "$1" = app-server && test "$ARKISM_CAPTURE_CHILD" = 1 && test -z "$ARKISM_TEST_INVENTORY_PRIVATE" || exit 1
read -r init
echo '{"id":1,"result":{}}'
read -r notification
read -r request
echo '{"id":2,"result":{"marketplaces":[{"plugins":[{"id":"example@local","enabled":false,"installed":true}]}],"marketplaceLoadErrors":[]}}'`, 1, false},
		{"unsupported", "exit 2", -1, true},
		{"closed input", `read -r init
exec 0<&-
echo '{"id":1,"result":{}}'
exit 2`, -1, true},
		{"unexpected exit", "exit 1", -1, false},
		{"malformed", "echo invalid", -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codexBin = filepath.Join(t.TempDir(), "codex")
			if err := os.WriteFile(codexBin, []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			rows, err := codexInstalledPlugins()
			if (err != nil) != (tc.count < 0) || errors.Is(err, errCodexInstalledUnsupported) != tc.unsupported {
				t.Fatalf("rows=%v err=%v", rows, err)
			}
			if err == nil && (len(rows) != tc.count || rows[0]["state"] != "off") {
				t.Fatal(rows)
			}
		})
	}
}
