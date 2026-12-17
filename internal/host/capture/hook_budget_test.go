package capture

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// testBudget is roomy enough for the index tests that are not about the budget.
var testBudget = host.Budget{Tokens: 4000, Chars: 4000}

// exactBudget is exactly the room the given lines take, each with its separator.
func exactBudget(lines ...string) host.Budget {
	all := host.Budget{Tokens: 1 << 20, Chars: 1 << 20}
	left := all.Spend(lines...)
	return host.Budget{Tokens: all.Tokens - left.Tokens, Chars: all.Chars - left.Chars}
}

// cost is what text takes from a budget, the way the hook counts it.
func cost(text string) host.Budget { return exactBudget(text) }

func TestDefaultBudgetsKeepTodaysSize(t *testing.T) {
	if sessionBudget() != (host.Budget{Tokens: 2600, Chars: 4000}) || promptBudget() != (host.Budget{Tokens: 1500, Chars: 4000}) {
		t.Fatal(sessionBudget(), promptBudget())
	}
	if sessionIndexBudget() != (host.Budget{Tokens: 1000, Chars: host.NoChars}) {
		t.Fatal(sessionIndexBudget())
	}
	t.Setenv("ARKISM_SESSION_INDEX_TOKENS", "300")
	t.Setenv("ARKISM_SESSION_INDEX_CHARS", "900")
	if sessionIndexBudget() != (host.Budget{Tokens: 300, Chars: 900}) {
		t.Fatal(sessionIndexBudget())
	}
}

// A Korean index fills to its token budget before its character ceiling; an English one, cheap in
// tokens, still stops at the character ceiling. Neither overflows either unit.
func TestSessionIndexTokenBudgetKoreanAndEnglish(t *testing.T) {
	t.Chdir(t.TempDir())
	capFake(t)
	t.Setenv("ARKISM_SESSION_INDEX_LINES", "1000")
	for _, c := range []struct{ name, text string }{{"korean", "한국어로 된 긴 선호 규칙입니다 정말로"}, {"english", "an English preference rule, kept short"}} {
		var rows []any
		for i := range 60 {
			rows = append(rows, standingRow(fmt.Sprintf("%032d", i), "user", fmt.Sprintf("2026-01-01T00:00:%02dZ", i), c.text))
		}
		capGet = func(path string, _ time.Duration) (map[string]any, error) {
			if strings.Contains(path, "kind=user") {
				return map[string]any{"items": rows}, nil
			}
			return map[string]any{"items": []any{}}, nil
		}
		limit := host.Budget{Tokens: 600, Chars: 1500}
		idx, err := sessionIndex("s", "", limit)
		// Counted the way the fill counts: the header as one block, then each line on its own.
		used := exactBudget(append([]string{indexHeader}, strings.Split(strings.TrimPrefix(idx.Full, indexHeader+"\n"), "\n")...)...)
		if err != nil || used.Tokens > limit.Tokens || used.Chars > limit.Chars || len(idx.IDs) == 0 || len(idx.IDs) == 60 {
			t.Fatal(c.name, err, used, len(idx.IDs))
		}
		// The next line would not have fit (one unit of slack: the closing line was reserved for
		// three digits), so the budget, not a line cap, ended the index, and in the expected unit.
		next := cost(indexLine(rows[len(idx.IDs)].(map[string]any), ""))
		tokensFull, charsFull := limit.Tokens-used.Tokens <= next.Tokens, limit.Chars-used.Chars <= next.Chars
		if c.name == "korean" && (!tokensFull || charsFull) || c.name == "english" && (!charsFull || tokensFull) {
			t.Fatal(c.name, used, next)
		}
	}
}

// A memory whose full line does not fit goes in as its summary ("…" and the id), never cut mid-way.
func TestSessionIndexUsesSummaryBeforeDropping(t *testing.T) {
	t.Chdir(t.TempDir())
	capFake(t)
	short := standingRow("aaaa0000000000000000000000000001", "user", "2026-01-03T00:00:00Z", "보고는 짧게")
	long := standingRow("bbbb0000000000000000000000000002", "user", "2026-01-02T00:00:00Z", strings.Repeat("아주 긴 규칙 ", 20))
	last := standingRow("cccc0000000000000000000000000003", "user", "2026-01-01T00:00:00Z", "마지막 규칙")
	capGet = func(path string, _ time.Duration) (map[string]any, error) {
		if strings.Contains(path, "kind=user") {
			return map[string]any{"items": []any{short, long, last}}, nil
		}
		return map[string]any{"items": []any{}}, nil
	}
	summary := indexSummary(long)
	if !strings.HasSuffix(summary, "… (id: bbbb0000000000000000000000000002)") {
		t.Fatal(summary)
	}
	limit := exactBudget(indexHeader, indexLine(short, ""), summary, indexLine(last, ""), fmt.Sprintf(indexMoreLine, 999))
	idx, err := sessionIndex("s", "", limit)
	lines := strings.Split(idx.Full, "\n")
	if err != nil || !reflect.DeepEqual(lines[len(lines)-3:], []string{indexLine(short, ""), summary, indexLine(last, "")}) {
		t.Fatal(err, idx.Full)
	}
	// One token less: the lowest-priority memory goes whole and the closing line counts it.
	limit.Tokens--
	idx, _ = sessionIndex("s", "", limit)
	if len(idx.IDs) != 2 || strings.Contains(idx.Full, "마지막") || !strings.HasSuffix(idx.Full, fmt.Sprintf(indexMoreLine, 1)) {
		t.Fatal(idx.Full)
	}
}

// Approved rules keep their priority order within the budget; one that does not fit is left out whole.
func TestDirectiveSectionWithinTokenBudget(t *testing.T) {
	capFake(t)
	rule := func(title, text string) map[string]any {
		return map[string]any{"active": true, "applies_to": "context", "title": title, "rule": text}
	}
	get := func(string, time.Duration) (map[string]any, error) {
		return map[string]any{"items": []any{rule("첫째", "강제 푸시 금지"), rule("둘째", strings.Repeat("긴 규칙 ", 40)), rule("셋째", "PR은 한국어로")}}, nil
	}
	first, third := "- 첫째: 강제 푸시 금지", "- 셋째: PR은 한국어로"
	text, err := directiveSectionFrom(get, exactBudget(directivesHeader, first, third), time.Second)
	if err != nil || text != directivesHeader+"\n"+first+"\n"+third {
		t.Fatal(err, text)
	}
	limit := exactBudget(directivesHeader, first, third)
	limit.Tokens--
	if text, _ = directiveSectionFrom(get, limit, time.Second); text != directivesHeader+"\n"+first {
		t.Fatal(text)
	}
}

// The per-turn recall block keeps the leading recalled memories that fit its token budget; the
// rest are not marked shown, so a later turn can bring them back.
func TestPromptBlockWithinTokenBudget(t *testing.T) {
	capFake(t)
	hookEnv(t)
	var raw []any
	for i := range 6 {
		m := memoryHit(fmt.Sprint("m", i), 1, "")
		m["kind"], m["text"] = "user", fmt.Sprintf("%d번 기억: %s", i, strings.Repeat("예산을 넘는 한국어 본문 ", 4))
		raw = append(raw, m)
	}
	fetch := func(string, string, int, float64) ([]any, error) { return raw, nil }
	t.Setenv("ARKISM_RECALL_BUDGET", "user=6:100000")
	old := promptMaxTokens
	t.Cleanup(func() { promptMaxTokens = old })
	promptMaxTokens = 100000
	all, _, err := promptPartsUsing("예산 질문입니다", "roomy", "", fetch, false)
	if err != nil || strings.Count(all.Full, "번 기억") != 6 {
		t.Fatal(err, all.Full)
	}
	lines := strings.Split(all.Full, "\n")
	promptMaxTokens = exactBudget(append([]string{promptHeader}, lines[len(lines)-6:len(lines)-3]...)...).Tokens
	part, delivery, err := promptPartsUsing("예산 질문입니다", "tight", "", fetch, false)
	if err != nil || part.Full != strings.Join(lines[:len(lines)-3], "\n") || len(delivery.Items) != 3 || cost(part.Full).Tokens > promptMaxTokens {
		t.Fatal(err, part.Full, len(delivery.Items))
	}
	for i, it := range delivery.Items {
		if it["id"] != fmt.Sprint("m", i) {
			t.Fatal("priority order", delivery.Items)
		}
	}
	promptMaxTokens = 5
	if part, delivery, _ = promptPartsUsing("예산 질문입니다", "none", "", fetch, false); part.Full != "" || len(delivery.Items) != 0 {
		t.Fatal(part.Full)
	}
}
