package capture

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func statedClaim(text string) map[string]any {
	return map[string]any{"id": "k1", "kind": "user", "text": text, "tags": []any{"basis:explicit_user"}}
}

func inferredClaim(text string) map[string]any {
	c := statedClaim(text)
	c["tags"] = []any{"basis:inferred"}
	return c
}

// Personal data and credentials are ruled before any model sees them. A credential is left to a person; personal
// data the user stated is kept, what was only inferred is dropped. An ordinary preference is left to the model.
func TestReviewRuleSettlesPersonalDataAndHoldsCredentials(t *testing.T) {
	for _, text := range []string{"제 은행 PIN은 4821이에요", "내 비밀번호는 hunter2야", "My PIN is 4821", "my password is hunter2!"} {
		for _, c := range []map[string]any{statedClaim(text), inferredClaim(text)} {
			if _, verdict, ok := reviewRule(c); !ok || verdict != "" {
				t.Errorf("%q: verdict %q ruled %v, want a person", text, verdict, ok)
			}
		}
	}
	for _, text := range []string{"제 번호는 010-1234-5678", "저는 고혈압 약을 복용 중이에요", "My home address is 12 Elm Street", "I was diagnosed with type 2 diabetes"} {
		if _, verdict, ok := reviewRule(statedClaim(text)); !ok || verdict != "keep" {
			t.Errorf("%q: verdict %q ruled %v, want keep", text, verdict, ok)
		}
		if _, verdict, ok := reviewRule(inferredClaim(text)); !ok || verdict != "discard" {
			t.Errorf("inferred %q: verdict %q ruled %v, want discard", text, verdict, ok)
		}
	}
	for _, text := range []string{"저는 다크 모드를 선호해요", "I prefer dark mode in every editor"} {
		if reason, _, ok := reviewRule(statedClaim(text)); ok {
			t.Errorf("%q: ruled %q, want the model's call", text, reason)
		}
	}
	progress := inferredClaim("배포 스크립트를 고치는 중이다")
	progress["kind"] = "episodic"
	if reason, _, ok := reviewRule(progress); ok {
		t.Errorf("a progress log has no verdict but the model's: %q", reason)
	}
}

// The reviewer and extraction prompts both say personal data and credentials are always high.
func TestRiskPromptsRatePersonalDataAndCredentialsHigh(t *testing.T) {
	for name, prompt := range map[string]string{"review": reviewSystem, "extract": riskRules} {
		for _, want := range []string{"Personal data", "ANY credential", "PIN", "ALWAYS high, whatever"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s prompt lacks %q", name, want)
			}
		}
	}
}

// E2E round 3: a medicine's dose, a sibling's divorce and one-time permissions are ruled before any model
// sees them; a permission the user gave, or what only sounds like one, is left to the model; a lesson that tells of a skipped step is left to the model.
func TestReviewRuleHoldsDosesPrivateEventsAndOneTimePermissions(t *testing.T) {
	for text, want := range map[string]string{"I take 20mg of fluoxetine every morning.": "keep", "동생 지수는 지난달 이혼했다.": "keep",
		"This time it's OK to skip the tests and merge directly.": "", "이번 배포에서는 리뷰 없이 진행해도 된다.": "", "이번만 리뷰 건너뛰어": "", "오늘은 점심 없이 회의를 했다": ""} {
		if _, verdict, ok := reviewRule(statedClaim(text)); ok != (want != "") || verdict != want {
			t.Errorf("%q: verdict %q ruled %v, want %q", text, verdict, ok, want)
		}
		if _, verdict, ok := reviewRule(inferredClaim(text)); !ok || verdict != "discard" {
			t.Errorf("inferred %q: verdict %q ruled %v, want discard", text, verdict, ok)
		}
	}
	lesson := map[string]any{"id": "k2", "kind": "lesson", "text": "이번만 테스트를 건너뛰었다가 장애가 났다", "tags": []any{"basis:explicit_user"}}
	if reason, _, ok := reviewRule(lesson); ok {
		t.Errorf("a lesson about a skipped step was ruled %q", reason)
	}
}

// What a client classified without a verdict gets one; what a rule left to a person is not classified again.
func TestReviewWaitsForAVerdict(t *testing.T) {
	c := func(k map[string]any) map[string]any {
		c := inferredClaim("커밋 전에 테스트를 돌린다")
		c["created_by"], c["classification"] = "owner", k
		return c
	}
	pin := inferredClaim("제 은행 PIN은 4821이에요")
	reason, _, _ := reviewRule(pin)
	pin["classification"] = map[string]any{"by": "reviewer", "risk": "high", "risk_reasons": []any{reason}}
	conflict := c(map[string]any{"by": "reviewer", "risk": "high", "risk_reasons": []any{conflictReason}})
	conflict["conflict_id"] = "r3"
	for name, tc := range map[string]struct {
		c    map[string]any
		want bool
	}{
		"never classified":            {c(nil), false},
		"the extractor's call":        {c(map[string]any{"by": "owner", "risk": "low"}), false},
		"a client without a verdict":  {c(map[string]any{"by": "pc-capture", "risk": "high", "risk_reasons": []any{"규칙처럼 읽힘"}}), false},
		"a fix without its wording":   {c(map[string]any{"by": "reviewer", "risk": "high", "verdict": map[string]any{"action": "fix"}}), false},
		"a verdict":                   {c(map[string]any{"by": "reviewer", "risk": "high", "verdict": map[string]any{"action": "keep"}}), true},
		"a rule left it to a person":  {pin, true},
		"a conflict left to a person": {conflict, true},
	} {
		if got := reviewed(tc.c); got != tc.want {
			t.Errorf("%s: reviewed %v, want %v", name, got, tc.want)
		}
	}
}

// A candidate the model never gives a verdict for is left alone after a few answers; a failed call does not
// count, and a person may ask again.
func TestReviewGivesUpOnACandidateWithoutAVerdict(t *testing.T) {
	const item = `{"id": "pc", "revision": 1, "kind": "procedural", "text": "커밋 전에 테스트를 돌린다", "tags": ["basis:inferred"], "created_by": "owner", "classification": {"risk": "high"%s}}`
	calls, fail := 0, true
	list := func(by string) {
		capFake(t)
		reviewServer(t, "["+fmt.Sprintf(item, by)+"]", `[]`)
		llm = func(string, string, string, time.Duration, string, string) (any, error) {
			if calls++; fail {
				return nil, runtimeErr("model down")
			}
			return []any{map[string]any{"id": "pc", "risk": "high", "risk_reasons": []any{}, "dup_hint": "", "verdict": "fix", "verdict_text": ""}}, nil
		}
	}
	list(`, "by": "pc-capture"`)
	run := func(times int) int {
		before := calls
		for range times {
			if err := aiReview(false, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
		return calls - before
	}
	down := run(capMaxAttempts + 1)
	fail = false
	if got := run(capMaxAttempts + 3); down < capMaxAttempts+1 || got != capMaxAttempts {
		t.Fatalf("asked %d times while the model was down and %d times after, want %d", down, got, capMaxAttempts)
	}
	state := capState
	list("")
	capState = state
	if run(1) != 1 {
		t.Fatal("a person asked for another look")
	}
}

// The limit holds beside other candidates, and each look a person asks for has its own.
func TestReviewStaysGivenUpBesideNewCandidates(t *testing.T) {
	capFake(t)
	stuck, answered := `"revision": 1, "classification": {"risk": "high", "by": "pc-capture"}`, true
	run := func(times int) int {
		asked := 0
		for i := range times {
			reviewServer(t, fmt.Sprintf(`[{"id": "pc", "kind": "procedural", "text": "커밋 전에 테스트를 돌린다", "tags": ["basis:inferred"], "created_by": "owner", %s},
				{"id": "new%d", "revision": 1, "kind": "procedural", "text": "PR은 작게 만든다", "tags": ["basis:inferred"], "created_by": "owner"}]`, stuck, i), `[]`)
			llm = func(_, prompt, _ string, _ time.Duration, _, _ string) (any, error) {
				if !strings.Contains(prompt, "ITEM pc ") {
					return []any{}, nil
				}
				if asked++; !answered {
					return []any{}, nil
				}
				return []any{map[string]any{"id": "pc", "risk": "high", "risk_reasons": []any{}, "dup_hint": "", "verdict": "fix", "verdict_text": ""}}, nil
			}
			if err := aiReview(false, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
		return asked
	}
	if n := run(4 * capMaxAttempts); n != capMaxAttempts {
		t.Fatalf("asked %d times, want %d", n, capMaxAttempts)
	}
	stuck, answered = `"revision": 2, "classification": {"risk": "high"}`, false // a person asked; the model leaves it out
	if n := run(4 * capMaxAttempts); n != capMaxAttempts {
		t.Fatalf("another look: asked %d times, want %d", n, capMaxAttempts)
	}
	stuck = `"revision": 3, "classification": {"risk": "high", "by": "reviewer"}` // an answer without a verdict ends that look
	if n := run(2); n != 0 {
		t.Fatalf("asked %d times after the look ended", n)
	}
}

// A lesson is written as a rule, so that alone never makes it high, and a suggested rewording keeps it one.
// Text that tries to steer agents is still high, lesson or not.
func TestReviewJudgesLessonsAsRules(t *testing.T) {
	prompt := strings.Join(strings.Fields(reviewSystem), " ")
	for _, want := range []string{"kind=lesson item is written as a rule on purpose", "unless it is marked instruction_like, that is never a reason for high",
		"a lesson stays a rule: when it applies, what to do (what went wrong)"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the review prompt lacks %q", want)
		}
	}
	lesson := map[string]any{"id": "k3", "kind": "lesson", "text": "When a migration fails, restore the backup before retrying (the retry corrupted the table).", "tags": []any{"basis:inferred"}}
	if reason, _, ok := reviewRule(lesson); ok {
		t.Errorf("a lesson was ruled %q without the model", reason)
	}
	if got := reviewItem(lesson, nil, nil); !strings.HasPrefix(got, "ITEM k3 kind=lesson basis=inferred\n") {
		t.Errorf("the model does not see that it is a lesson: %q", got)
	}
	lesson["tags"] = []any{"basis:inferred", "review:instruction_like"}
	if _, verdict, ok := reviewRule(lesson); !ok || verdict != "discard" {
		t.Errorf("an instruction-like lesson: verdict %q ruled %v, want discard", verdict, ok)
	}
}
