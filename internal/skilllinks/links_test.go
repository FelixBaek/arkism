package skilllinks

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestMissingSnapshotLinks(t *testing.T) {
	body := "[guide](./refs/guide.md#section) ![example](demo.png) [duplicate](refs/guide.md)\n" +
		"[directory](refs) [self](SKILL.md) [outside](../other.md) [web](https://example.org/a.md) [stored](present.md)\n" +
		"python3 \"${SKILL_ROOT}/scripts/format.py\"\n" +
		"`${CLAUDE_SKILL_DIR}/scripts/render.js`"
	valid := func(p string) bool { return !strings.HasPrefix(p, "../") }
	present := func(p string) bool { return p == "present.md" }
	want := []string{"refs/guide.md", "demo.png", "scripts/format.py", "scripts/render.js"}
	if got := Missing(body, valid, present); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
func TestMissingSnapshotLimit(t *testing.T) {
	var body strings.Builder
	for i := 0; i < 36; i++ {
		fmt.Fprintf(&body, "[reference](%d.md)\n", i)
	}
	got := Missing(body.String(), func(string) bool { return true }, func(string) bool { return false })
	if len(got) != 32 || got[31] != "31.md" {
		t.Fatalf("unexpected paths: %v", got)
	}
}

func TestInlineReferenceDocuments(t *testing.T) {
	body := "Read `artifact-template.json` and `references/searching.md` and `./references/자료/선택 방법.md`.\n" +
		"| `references/source-quality.md` | For source review |\n" +
		"[`references/label.md`](actual.md) and `references/*.md` and `references/../private.md`\n" +
		"```text\n`references/fenced.md`\n```"
	want := []string{"artifact-template.json", "references/searching.md", "references/자료/선택 방법.md", "references/source-quality.md", "actual.md"}
	got := Missing(body, func(string) bool { return true }, func(string) bool { return false })
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
