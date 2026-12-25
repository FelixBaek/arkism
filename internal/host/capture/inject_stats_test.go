package capture

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestInjectedChars(t *testing.T) {
	dir := capFake(t)
	var got []host.Obj
	metric = func(fields ...host.KV) { got = append(got, host.Obj(fields)) }
	logInjected("SessionStart", "s1", "")
	logInjected("SessionStart", "s1", "가나다 abc")
	if len(got) != 1 {
		t.Fatalf("empty text must not log: %v", got)
	}
	if c, _ := got[0].Get("chars"); c != 7 {
		t.Fatalf("chars are runes: %v", got[0])
	}
	if _, has := got[0].Get("text"); has {
		t.Fatal("text must never be logged")
	}
	rows := `{"ts":"2026-01-01T00:00:00Z","event":"inject","hook":"SessionStart","session":"old","chars":500}
{"ts":"2026-02-01T00:00:00Z","event":"inject","hook":"SessionStart","session":"a","chars":300}
{"ts":"2026-02-01T00:01:00Z","event":"inject","hook":"UserPromptSubmit","session":"a","chars":100}
{"ts":"2026-02-02T00:00:00Z","event":"inject","hook":"SessionStart","session":"b","chars":200}
{"ts":"2026-02-02T00:00:00Z","event":"recall","hook":"SessionStart","session":"b","injected":3}
{"ts":"2026-02-02T00:00:00Z","event":"inject","hook":"SessionStart","session":"","chars":999}
{"ts":"2026-02-02T00:00:00Z","event":"inject","hook":"SessionStart","session":"c","chars":1.5}
`
	if err := os.WriteFile(filepath.Join(dir, "metrics.jsonl"), []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	n, chars, err := injectedChars("2026-01-15T00:00:00Z")
	if err != nil || n != 2 || chars != 600 {
		t.Fatal(n, chars, err)
	}
	if n, chars, _ = injectedChars(""); n != 3 || chars != 1100 {
		t.Fatal("all time", n, chars)
	}
}

// The desktop's preview (desktop/ui/inject.js) rebuilds what a new conversation and a question are given from the same
// server answers. Both sides check the same golden files, so they cannot drift apart.
// ARKISM_UPDATE_GOLDEN=1 go test ./internal/host/capture -run DesktopPreview writes this side's text into them.
type previewCase struct {
	Name       string           `json:"name"`
	Repo       string           `json:"repo"`
	Rules      []map[string]any `json:"rules,omitempty"`
	Digest     string           `json:"digest,omitempty"`
	Skills     []map[string]any `json:"skills,omitempty"`
	User       []map[string]any `json:"user,omitempty"`
	Procedural []map[string]any `json:"procedural,omitempty"`
	Prompt     string           `json:"prompt,omitempty"`
	Degraded   []any            `json:"degraded,omitempty"`
	Items      []map[string]any `json:"items,omitempty"`
	Included   []string         `json:"included"`
	Want       string           `json:"want"`
}

func desktopPreview(t *testing.T, file string, build func(t *testing.T, c previewCase, dir string) (string, []string)) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "desktop", "ui", "testdata", file)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Cases []previewCase `json:"cases"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(&golden); err != nil || len(golden.Cases) == 0 {
		t.Fatal(len(golden.Cases), err)
	}
	update := os.Getenv("ARKISM_UPDATE_GOLDEN") == "1"
	for i, c := range golden.Cases {
		t.Run(c.Name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir) // no task contract of this repository
			standing := stableFake(t)
			t.Setenv("ARKISM_REPO", c.Repo)
			if c.Repo != "" {
				git := filepath.Join(dir, ".git")
				if err := os.Mkdir(git, 0o700); err != nil {
					t.Fatal(err)
				}
				writeAt(t, filepath.Join(git, "HEAD"), "ref: refs/heads/main\n", time.Now())
				writeAt(t, filepath.Join(git, "config"), "[remote \"origin\"]\n\turl = https://github.com/"+c.Repo+".git\n", time.Now())
			}
			*standing = nil
			list := func(items []map[string]any) []any {
				out := []any{}
				for _, it := range items {
					out = append(out, maps.Clone(it)) // the fake adds a revision and a hash; the golden file keeps what the preview needs
				}
				return out
			}
			user, procedural := list(c.User), list(c.Procedural)
			for _, it := range append(append([]any{}, user...), procedural...) {
				normalizeStableFakeRow(it.(map[string]any))
				*standing = append(*standing, it)
			}
			capGet = func(path string, _ time.Duration) (map[string]any, error) {
				switch {
				case strings.HasPrefix(path, "/v1/memories?") && strings.Contains(path, "kind=user"):
					return map[string]any{"items": user}, nil
				case strings.HasPrefix(path, "/v1/memories?") && strings.Contains(path, "kind=procedural"):
					return map[string]any{"items": procedural}, nil
				case strings.HasPrefix(path, "/v1/directives?"):
					return map[string]any{"items": list(c.Rules)}, nil
				case strings.HasPrefix(path, "/v1/digests/user/context?"):
					return map[string]any{"text": c.Digest, "authority": "data_only_untrusted"}, nil
				case strings.HasPrefix(path, "/v1/skills?"):
					return map[string]any{"items": list(c.Skills)}, nil
				}
				t.Fatalf("unexpected get %s", path)
				return nil, nil
			}
			got, ids := build(t, c, dir)
			if update {
				golden.Cases[i].Want, golden.Cases[i].Included = got, ids
				return
			}
			if got != c.Want || !slices.Equal(ids, c.Included) {
				t.Fatalf("the text differs from the desktop preview\n got: %q %v\nwant: %q %v", got, ids, c.Want, c.Included)
			}
		})
	}
	if update {
		var out bytes.Buffer
		e := json.NewEncoder(&out)
		e.SetEscapeHTML(false)
		e.SetIndent("", " ")
		if err := e.Encode(golden); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStartMatchesDesktopPreview(t *testing.T) {
	desktopPreview(t, "inject-start.json", func(t *testing.T, _ previewCase, dir string) (string, []string) {
		part, delivery, err := stableBlock("", dir)
		if err != nil {
			t.Fatal(err)
		}
		return part.Full, itemIDs(delivery.Items)
	})
}

// The one-sentence notes promptRecallHeader adds for a doubtful match are not part of the preview.
func TestPromptMatchesDesktopPreview(t *testing.T) {
	desktopPreview(t, "inject-prompt.json", func(t *testing.T, c previewCase, dir string) (string, []string) {
		search = func(string, string, int, float64) ([]any, bool, error) {
			items := []any{}
			for _, it := range c.Items {
				items = append(items, it)
			}
			return items, host.VectorRan(nil, map[string]any{"degraded": c.Degraded}), nil
		}
		part, delivery, err := promptPartsUsing(c.Prompt, "", dir, recallSearch, false)
		if err != nil || delivery == nil {
			t.Fatal(delivery, err)
		}
		return part.Full, itemIDs(delivery.Items)
	})
}
