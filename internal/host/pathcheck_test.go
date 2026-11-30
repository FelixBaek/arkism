package host

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMissingPaths(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "pkg")
	for _, d := range []string{filepath.Join(root, ".git"), filepath.Join(root, "internal", "a"), sub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(root, "internal", "a", "x.go"), filepath.Join(sub, "local.txt")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	abs := filepath.Join(root, "internal", "a", "x.go")
	text := "internal/a/x.go:12 은 있고 internal/a/y.go 는 없다. ./local.txt 와 ../pkg/local.txt 는 cwd 기준. " +
		abs + " 그대로, /nope-st818/z.md 없음. 비율 1/2.5 와 https://example.com/p/q.html 은 경로가 아니다. internal/a/y.go 두 번."
	got := MissingPaths(sub, text, "original")
	if want := []string{"internal/a/y.go", "/nope-st818/z.md"}; !slices.Equal(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	t.Setenv("HOME", sub)
	t.Setenv("USERPROFILE", sub)
	if got, want := MissingPaths(sub, "~/local.txt 있고 ~/gone.md 없다. path/filepath.Join 과 os/exec.Cmd, net/url.URL 은 Go 이름. docs/Guide.PDF 도 없다."), []string{"~/gone.md", "docs/Guide.PDF"}; !slices.Equal(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	// a lone file at / or after ./ ../ counts; bare names and protocol-relative URLs do not.
	if got, want := MissingPaths(sub, "/gone-st818.md, ./gone.md, ../gone.md 없음. README.md, Next.js 는 이름뿐. 문서/gone.md 와 설정/sub/config.yaml 은 절대경로가 아니다. gone//double.md 는 통째로 본다. src=//cdn.example.com/a/b.js 와 //cdn.example.com/c.js 는 URL."), []string{"/gone-st818.md", "./gone.md", "../gone.md", "gone//double.md"}; !slices.Equal(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	if got := MissingPaths(sub, "경로 없음"); got != nil {
		t.Fatal(got)
	}
	many := ""
	for i := range 12 {
		many += " gone/f" + string(rune('a'+i)) + ".go"
	}
	if got := MissingPaths(sub, many); len(got) != maxCheckedPaths {
		t.Fatal(len(got))
	}
}

func TestMissingPathsWindowsAndRepoBoundary(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := MissingPaths(root, "Run Z:\\RUNNER~1\\arkism-test\\gone.ps1 and skip \\\\host\\share\\x.ps1"); !slices.Equal(got, []string{"Z:/RUNNER~1/arkism-test/gone.ps1"}) {
		t.Fatal(got)
	}
	if RepoLocalPaths(root, true, []string{"../other-project/gone.ps1"}) {
		t.Fatal("outside project accepted")
	}
}
