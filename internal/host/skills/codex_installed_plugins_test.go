package skills

import (
	"bufio"
	"bytes"
	"errors"
	"strings"
	"testing"
)

func useLegacyCodexPluginFixture(t *testing.T) {
	t.Helper()
	old := readCodexInstalled
	readCodexInstalled = func() ([]map[string]any, error) { return nil, errCodexInstalledUnsupported }
	t.Cleanup(func() { readCodexInstalled = old })
}

func TestCodexInstalledReadOnlyProtocol(t *testing.T) {
	const initReply = `{"id":1,"result":{}}` + "\n"
	for _, tc := range []struct {
		name, reply string
		count       int
		unsupported bool
	}{
		{"installed enabled and disabled only", `{"id":2,"result":{"marketplaces":[{"plugins":[{"id":"one@store","installed":true,"enabled":true},{"id":"two@store","installed":true,"enabled":false},{"id":"suggestion@store","installed":false,"enabled":true}]}],"marketplaceLoadErrors":[]}}`, 2, false},
		{"empty", `{"id":2,"result":{"marketplaces":[],"marketplaceLoadErrors":[]}}`, 0, false},
		{"partial read", `{"id":2,"result":{"marketplaces":[],"marketplaceLoadErrors":[{}]}}`, -1, false},
		{"unspecified health", `{"id":2,"result":{"marketplaces":[]}}`, -1, false},
		{"unspecified enabled", `{"id":2,"result":{"marketplaces":[{"plugins":[{"id":"one@store","installed":true}]}],"marketplaceLoadErrors":[]}}`, -1, false},
		{"unsupported", `{"id":2,"error":{"code":-32601}}`, -1, true},
		{"backend failure", `{"id":2,"error":{"code":-32001}}`, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			rows, err := readInstalledPluginProtocol(&out, bufio.NewScanner(strings.NewReader(initReply+tc.reply)))
			if (err != nil) != (tc.count < 0) || errors.Is(err, errCodexInstalledUnsupported) != tc.unsupported {
				t.Fatalf("rows=%v err=%v", rows, err)
			}
			if err == nil && (len(rows) != tc.count || (tc.count == 2 && (rows[0]["state"] != "on" || rows[1]["state"] != "off"))) {
				t.Fatal(rows)
			}
			if s := out.String(); strings.Count(s, "\n") != 3 || !strings.Contains(s, `"method":"plugin/installed"`) {
				t.Fatal(s)
			}
		})
	}
}
