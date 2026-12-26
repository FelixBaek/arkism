package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tiktoken-go/tokenizer"
)

func TestContextBudgetPacking(t *testing.T) {
	for _, encoding := range []string{"cl100k_base", "o200k_base"} {
		t.Run(encoding, func(t *testing.T) {
			short := Hit{ID: "short", Text: "안녕하세요 🔑 é <>&", Authority: AuthorityDataOnly, Sources: []SourceRef{{SourceID: "proof"}}}
			small := ContextBundle{Items: []Hit{short}}
			if e := packContext(testCtx, &small, 64000, encoding); e != nil {
				t.Fatal(e)
			}
			long := short
			long.ID = "large"
			long.Summary = strings.Repeat("summary ", 2000)
			out := ContextBundle{Items: []Hit{long, short, short}}
			if e := packContext(testCtx, &out, small.TokensUsed, encoding); e != nil {
				t.Fatal(e)
			}
			if len(out.Items) != 1 || out.Items[0].ID != "short" || out.TokensUsed != small.TokensUsed {
				t.Fatal("exact bound not enforced", out)
			}
			var decoded struct {
				Authority string      `json:"authority"`
				Items     []packedHit `json:"items"`
			}
			if e := json.Unmarshal([]byte(out.ContextData), &decoded); e != nil || decoded.Authority != AuthorityDataOnly || structuredText(decoded.Items) != packedText(out.Items) {
				t.Fatal("data serialization differs", e)
			}
			codec, _ := tokenizer.Get(tokenizer.Encoding(encoding))
			if n, e := codec.Count(out.ContextData); e != nil || n != out.TokensUsed {
				t.Fatal(n, e)
			}
			out = ContextBundle{Items: []Hit{short}}
			if e := packContext(testCtx, &out, small.TokensUsed-1, encoding); e != nil || len(out.Items) != 0 {
				t.Fatal("one token overflow", out, e)
			}
			if e := packContext(testCtx, &out, 1, encoding); !errors.Is(e, ErrInvalid) {
				t.Fatal(e)
			}
		})
	}
	ctx, cancel := context.WithCancel(testCtx)
	cancel()
	if e := packContext(ctx, &ContextBundle{}, 64000, "o200k_base"); !errors.Is(e, ErrUnavailable) {
		t.Fatal(e)
	}
}

func TestSearchBudgetUsageAndFailures(t *testing.T) {
	f := newFixture(t)
	m := f.activeMemory("budget 안녕하세요 기억", "budget")
	in := SearchInput{Scope: scopeA, Query: "budget", BudgetTokens: 64000, TokenEncoding: "o200k_base"}
	full, e := f.svc.Search(testCtx, f.human, in)
	if e != nil || len(full.Items) != 1 || full.ContextData == "" {
		t.Fatal(full, e)
	}
	// Margin: score and timestamp digits shift by a token or two between searches.
	in.BudgetTokens = full.TokensUsed - 20
	out, e := f.svc.Search(testCtx, f.human, in)
	if e != nil || len(out.Items) != 0 || out.TokensUsed > in.BudgetTokens {
		t.Fatal(out, e)
	}
	receipt, e := f.repo.Get(testCtx, "jobs", scopeA, out.ContextID)
	if e != nil || len(receipt.Usage.Items) != 0 || strings.Contains(structuredText(receipt), m.Text) {
		t.Fatal("usage not bounded", receipt, e)
	}
	before := len(f.repo.rows("jobs"))
	for _, invalid := range []SearchInput{
		{Scope: scopeA, Query: "budget", BudgetTokens: 1, TokenEncoding: "o200k_base"},
		{Scope: scopeA, Query: "budget", BudgetTokens: 10},
		{Scope: scopeA, Query: "budget", TokenEncoding: "o200k_base"},
		{Scope: scopeA, Query: "budget", BudgetTokens: 10, TokenEncoding: "unknown"},
		{Scope: scopeA, Query: "budget", BudgetTokens: 64001, TokenEncoding: "o200k_base"},
	} {
		out, e = f.svc.Search(testCtx, f.human, invalid)
		if !errors.Is(e, ErrInvalid) || out.ContextData != "" || len(f.repo.rows("jobs")) != before {
			t.Fatal(out, e)
		}
	}
	in.BudgetTokens = 64000
	f.repo.failAudit = true
	out, e = f.svc.Search(testCtx, f.human, in)
	if !errors.Is(e, ErrUnavailable) || out.ContextData != "" || out.TokensUsed != 0 || len(f.repo.rows("jobs")) != before {
		t.Fatal("audit failure leaked context", out, e)
	}
	f.repo.failAudit = false
	f.svc.Auth = reviewDenyAuth{Authorizer: f.auth, denyID: m.ID}
	out, e = f.svc.Search(testCtx, f.human, in)
	if e != nil || len(out.Items) != 0 || strings.Contains(out.ContextData, m.Text) {
		t.Fatal("denied data leaked", out, e)
	}
}

// Golden counts from Python tiktoken 0.14.0 encode_ordinary, independently run
// on server. Special-token-looking source text remains ordinary data.
func TestContextTokenizerGolden(t *testing.T) {
	texts := []string{"Hello, world!", "안녕하세요. 기억과 스킬을 관리합니다.", "<|endoftext|> 🔑 é 中文"}
	for encoding, want := range map[string][]int{"cl100k_base": {4, 18, 13}, "o200k_base": {4, 11, 12}} {
		codec, e := tokenizer.Get(tokenizer.Encoding(encoding))
		if e != nil {
			t.Fatal(e)
		}
		for i, text := range texts {
			if n, e := codec.Count(text); e != nil || n != want[i] {
				t.Fatal(encoding, i, n, e)
			}
		}
	}
}

func TestContextBudgetWorkBounds(t *testing.T) {
	for _, text := range []string{strings.Repeat("가", 64000), strings.Repeat("a", 64000), strings.Repeat(" ", 64000)} {
		out := ContextBundle{Items: []Hit{{Text: text}, {ID: "short", Text: "short fact"}}, Explain: &RecallExplain{}}
		e := packContext(testCtx, &out, 64000, "o200k_base")
		if e != nil || len(out.Items) != 1 || out.Items[0].ID != "short" || out.Explain.Dropped["unmeasurable_text"] != 1 || out.BudgetDropped != 0 {
			t.Fatal("one unbroken text must cost only itself", len(out.Items), out.Explain.Dropped, e)
		}
	}
	if !boundedTokenRuns(strings.Repeat("a", 4096)) || boundedTokenRuns(strings.Repeat("a", 4097)) {
		t.Fatal("run boundary")
	}
}

// Provisional and conversation lanes only use what approved items leave, and
// the provisional notice survives only while a provisional hit does.
func TestContextProvisionalAndConversationLanes(t *testing.T) {
	bundle := func() ContextBundle {
		return ContextBundle{
			Items:             []Hit{{ID: "approved", Text: "approved fact"}},
			Provisional:       []Hit{{ID: "pending", Text: "pending fact"}},
			ProvisionalNotice: "provisional notice",
			Conversation:      []Hit{{ID: "turn", Text: "conversation turn"}},
			Explain:           &RecallExplain{},
		}
	}
	full := bundle()
	if err := packContext(testCtx, &full, 64000, "cl100k_base", true); err != nil {
		t.Fatal(err)
	}
	if len(full.Provisional) != 1 || full.ProvisionalNotice != "provisional notice" || len(full.Conversation) != 1 ||
		!strings.Contains(full.ContextData, `"provisional_notice":"provisional notice"`) || !strings.Contains(full.ContextData, "conversation turn") {
		t.Fatalf("lanes not packed: %+v", full)
	}
	itemsOnly := ContextBundle{Items: []Hit{{ID: "approved", Text: "approved fact"}}}
	if err := packContext(testCtx, &itemsOnly, 64000, "cl100k_base"); err != nil {
		t.Fatal(err)
	}
	tight := bundle()
	if err := packContext(testCtx, &tight, itemsOnly.TokensUsed, "cl100k_base", true); err != nil {
		t.Fatal(err)
	}
	if len(tight.Items) != 1 || len(tight.Provisional) != 0 || tight.ProvisionalNotice != "" || len(tight.Conversation) != 0 ||
		strings.Contains(tight.ContextData, "provisional") || tight.TokensUsed != itemsOnly.TokensUsed {
		t.Fatalf("side lanes exceeded the budget: %+v", tight)
	}
	if d := tight.Explain.Dropped; d["provisional_token_budget"] != 1 || d["conversation_token_budget"] != 1 {
		t.Fatalf("drops = %v", d)
	}
	off := bundle()
	if err := packContext(testCtx, &off, 64000, "cl100k_base"); err != nil || strings.Contains(off.ContextData, "conversation turn") {
		t.Fatalf("conversation lane packed without opt-in: %v %q", err, off.ContextData)
	}
}

// An unmeasurable side-lane hit is dropped and named, and the pack goes on without it.
func TestContextSideLaneDropsUnmeasurableText(t *testing.T) {
	unbounded := Hit{Text: strings.Repeat("a", 5000)}
	for name, out := range map[string]ContextBundle{
		"provisional":  {Provisional: []Hit{unbounded}},
		"conversation": {Conversation: []Hit{unbounded}},
	} {
		out.Explain = &RecallExplain{}
		if err := packContext(testCtx, &out, 64000, "cl100k_base", true); err != nil || len(out.Provisional)+len(out.Conversation) != 0 || out.Explain.Dropped["unmeasurable_text"] != 1 {
			t.Fatalf("%s: error = %v, dropped = %v", name, err, out.Explain.Dropped)
		}
	}
}

func TestContextTokenPacker(t *testing.T) {
	p, err := newTokenPacker(12, 4)
	if err != nil || p.used != 4 {
		t.Fatal(p, err)
	}
	one := p.count("one two")
	if one <= 0 || !p.fits("one two") || p.used != 4+one {
		t.Fatalf("count %d used %d", one, p.used)
	}
	before := p.used
	if p.fits(strings.Repeat("word ", 20)) || p.used != before {
		t.Fatalf("overflow accepted or charged: used %d", p.used)
	}
	if n := p.count(make(chan int)); n != 0 {
		t.Fatalf("unmarshalable value counted as %d", n)
	}
}

// packedText is what packing must write for items.
func packedText(items []Hit) string {
	packed := make([]packedHit, len(items))
	for i, h := range items {
		packed[i] = packHit(h)
	}
	return structuredText(packed)
}

func TestContextPackedHitKeepsWhatAModelReads(t *testing.T) {
	at := func(s string) *time.Time { v, _ := time.Parse(time.RFC3339, s); return &v }
	h := Hit{
		Collection: colMemories, ID: "m1", Revision: 3, Kind: "decision", Text: "결제사를 바꿨다.", Scope: scopeA, Status: "active", Digest: "d", Sources: []SourceRef{{SourceID: "s"}},
		CreatedAt: at("2026-12-09T20:00:00Z"), EffectiveAt: at("2026-12-09T20:00:00Z"), Occurred: &RecallTimeWindow{From: *at("2026-12-09T15:00:00Z"), To: *at("2026-12-11T15:00:00Z")},
		MemoryContext: &MemoryContext{Domains: []string{"work"}, EvidenceKind: "user_statement", SemanticKind: "fact", Applicability: "한국 결제만"},
		Tags:          []string{"capture", "session:abc", "결제"}, ConflictPending: true, TrustLevel: "user_verified", Authority: AuthorityDataOnly,
	}
	want := `{"collection":"memories","id":"m1","revision":3,"kind":"decision","text":"결제사를 바꿨다.","happened":"2026-12-10/2026-12-11","saved":"2026-12-10","applicability":"한국 결제만","conflict_pending":true,"tags":["결제"],"trust_level":"user_verified","authority":"data_only_untrusted"}`
	if raw, err := json.Marshal(packHit(h)); err != nil || string(raw) != want {
		t.Fatalf("got  %s\nwant %s (%v)", raw, want, err)
	}
}

func TestSmallBudgetsHoldShortMemories(t *testing.T) {
	f := newFixture(t)
	for _, text := range []string{"급여일은 매달 10일이다.", "급여일 전날에 카드값을 확인한다.", "급여일이 주말이면 금요일에 받는다.", "급여일 알림은 아침 9시에 온다.", "급여일에는 적금을 먼저 넣는다."} {
		f.activeMemory(text)
	}
	for budget, atLeast := range map[int]int{120: 0, 300: 2, 500: 4, 1000: 5} {
		out := f.search(f.human, SearchInput{Scope: scopeA, Query: "급여일", Limit: 5, BudgetTokens: budget, TokenEncoding: "cl100k_base"})
		if len(out.Items) < atLeast || len(out.Items)+out.BudgetDropped != 5 || out.TokensUsed > budget {
			t.Errorf("budget %d: %d items in %d tokens, %d reported as left out", budget, len(out.Items), out.TokensUsed, out.BudgetDropped)
		}
		t.Logf("budget %d: %d items in %d tokens", budget, len(out.Items), out.TokensUsed)
	}
}
