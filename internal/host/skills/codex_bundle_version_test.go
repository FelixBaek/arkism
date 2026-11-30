package skills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCodexBundleVersionRequiresOneMatchingManifest(t *testing.T) {
	for _, tc := range []struct{ name, id, file, version, extra, want string }{
		{"verified", "one@repo", `{"name":"one","version":"1.2.3"}`, "1.2.3", "", "1.2.3"},
		{"ambiguity", "one@repo", `{"name":"one","version":"1.2.3"}`, "1.2.3", "1.2.4", ""},
		{"identity mismatch", "one@repo", `{"name":"two","version":"1.2.3"}`, "1.2.3", "", ""},
		{"metadata mismatch", "one@repo", `{"name":"one","version":"2.0.0"}`, "1.2.3", "", ""},
		{"incomplete manifest", "one@repo", "{", "1.2.3", "", ""},
		{"path escaping", "../one@repo", "{}", "1.2.3", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "plugins", "cache", "repo", "one")
			metadata := filepath.Join(dir, tc.version, ".codex-plugin")
			if err := os.MkdirAll(metadata, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(metadata, "plugin.json"), []byte(tc.file), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.extra != "" {
				if err := os.Mkdir(filepath.Join(dir, tc.extra), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if got := codexBundleVersion(root, tc.id); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}
