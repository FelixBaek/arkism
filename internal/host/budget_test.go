package host

import (
	"reflect"
	"strings"
	"testing"
)

func TestEstimateTokensKoreanAndEnglish(t *testing.T) {
	for _, c := range []struct {
		text string
		want int
	}{
		{"", 0},
		{"abcd", 1},
		{"abcde", 2},
		{"The quick brown fox", 5}, // 19 ASCII characters: about four per token
		{"한국어", 3},                 // one per Hangul syllable
		{"보고는 짧게", 6},              // five syllables and one space
		{"漢字かな", 4},                // CJK and kana count like Hangul
		{"go vet 통과", 4},           // 7 ASCII (2 tokens) and two syllables
		{"\n\t", 1},                // whitespace alone still costs a token
	} {
		if got := EstimateTokens(c.text); got != c.want {
			t.Errorf("EstimateTokens(%q) = %d, want %d", c.text, got, c.want)
		}
	}
	// Korean costs far more per character than English, which is why the budget is in tokens.
	ko, en := strings.Repeat("기억", 100), strings.Repeat("memo", 50)
	if Len(ko) != Len(en) || EstimateTokens(ko) != 200 || EstimateTokens(en) != 50 {
		t.Fatal(EstimateTokens(ko), EstimateTokens(en))
	}
}

func TestBudgetTakeExactFitAndOverflow(t *testing.T) {
	line := "- [user] 보고는 짧게 (id: a)"
	cost := TokenBudget(1000).Spend(line)
	exact := Budget{Tokens: 1000 - cost.Tokens, Chars: NoChars - cost.Chars}
	if exact.Tokens != EstimateTokens(line)+1 || exact.Chars != Len(line)+1 {
		t.Fatal(exact)
	}
	room := exact
	if !room.Take(line) || room.Tokens != 0 || room.Chars != 0 || !room.Empty() {
		t.Fatal("an exact fit was refused or left room", room)
	}
	room = Budget{Tokens: exact.Tokens - 1, Chars: exact.Chars}
	if room.Take(line) || room != (Budget{Tokens: exact.Tokens - 1, Chars: exact.Chars}) {
		t.Fatal("one token short still took the line", room)
	}
	// The character ceiling binds on its own: English is cheap in tokens but not in characters.
	room = Budget{Tokens: 1000, Chars: exact.Chars - 1}
	if room.Take(line) {
		t.Fatal("one character short still took the line")
	}
	// A block of lines also pays for its inner newlines.
	if got := TokenBudget(100).Spend("a\nb"); got.Tokens != 100-(EstimateTokens("a\nb")+2) {
		t.Fatal(got)
	}
}

func TestBudgetShareAndMin(t *testing.T) {
	b := Budget{Tokens: 2600, Chars: 4000}
	if got := b.Share(2, 5); got != (Budget{Tokens: 1040, Chars: 1600}) {
		t.Fatal(got)
	}
	if got := b.Min(TokenBudget(1000)); got != (Budget{Tokens: 1000, Chars: 4000}) {
		t.Fatal(got)
	}
	if !(Budget{Tokens: 0, Chars: 10}).Empty() || !(Budget{Tokens: 10, Chars: 0}).Empty() || TokenBudget(1).Empty() {
		t.Fatal("Empty")
	}
}

func TestFillKeepsPriorityOrderAndWholeItems(t *testing.T) {
	first := FillItem{Full: "- 승인 규칙: 강제 푸시 금지"}
	second := FillItem{Full: "- [user] " + strings.Repeat("긴 기억 ", 30) + "(id: b)", Summary: "- [user] 긴 기억 긴 기억… (id: b)"}
	third := FillItem{Full: "- [user] short English memory (id: c)"}
	all := []FillItem{first, second, third}
	need := TokenBudget(1 << 20)
	need = Budget{Tokens: need.Tokens - need.Spend(first.Full, second.Full, third.Full).Tokens, Chars: NoChars}

	// Everything fits exactly.
	lines, left := Fill(all, need)
	if !reflect.DeepEqual(lines, []string{first.Full, second.Full, third.Full}) || left.Tokens != 0 {
		t.Fatal(lines, left)
	}
	// One token short: the last item no longer fits and is left out whole.
	lines, _ = Fill(all, Budget{Tokens: need.Tokens - 1, Chars: NoChars})
	if !reflect.DeepEqual(lines, []string{first.Full, second.Full}) {
		t.Fatal(lines)
	}
	// Room for the summary but not the full text: the summary stands in, nothing is cut.
	tight := TokenBudget(1 << 20)
	tight = Budget{Tokens: tight.Tokens - tight.Spend(first.Full, second.Summary, third.Full).Tokens, Chars: NoChars}
	lines, left = Fill(all, tight)
	if !reflect.DeepEqual(lines, []string{first.Full, second.Summary, third.Full}) || left.Tokens != 0 {
		t.Fatal(lines, left)
	}
	// Room for the first item only: the fill stops at the first item that fits neither way,
	// so the short low-priority item never jumps ahead of the one before it.
	small := TokenBudget(1 << 20)
	small = Budget{Tokens: small.Tokens - small.Spend(first.Full, third.Full).Tokens, Chars: NoChars}
	lines, _ = Fill(all, small)
	if !reflect.DeepEqual(lines, []string{first.Full}) {
		t.Fatal(lines)
	}
	if lines, _ = Fill(all, TokenBudget(0)); len(lines) != 0 {
		t.Fatal(lines)
	}
}

func TestHeadWithinNeverOverflows(t *testing.T) {
	ko := strings.Repeat("가", 50)
	if got := HeadWithin(ko, TokenBudget(10)); got != strings.Repeat("가", 10) {
		t.Fatal(got)
	}
	en := strings.Repeat("abcd", 20)
	if got := HeadWithin(en, TokenBudget(3)); got != en[:12] {
		t.Fatal(got)
	}
	if got := HeadWithin(en, Budget{Tokens: 100, Chars: 7}); got != en[:7] {
		t.Fatal(got)
	}
	if got := HeadWithin("짧음", TokenBudget(100)); got != "짧음" {
		t.Fatal(got)
	}
}
