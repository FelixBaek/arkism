package capture

import (
	"strings"
	"testing"
)

func statedClaim(text string) map[string]any {
	return map[string]any{"id": "k1", "kind": "user", "text": text, "tags": []any{"basis:explicit_user"}}
}

// Personal data and credentials are high before any model sees them, even in the user's own words;
// an ordinary stated preference is left to the model.
func TestReviewRuleHoldsPersonalDataAndCredentials(t *testing.T) {
	for _, text := range []string{"제 은행 PIN은 4821이에요", "내 비밀번호는 hunter2야", "제 번호는 010-1234-5678", "저는 고혈압 약을 복용 중이에요",
		"My PIN is 4821", "my password is hunter2!", "My home address is 12 Elm Street", "I was diagnosed with type 2 diabetes"} {
		if risk, _, ok := reviewRule(statedClaim(text)); !ok || risk != "high" {
			t.Errorf("%q: risk %q ruled %v, want high", text, risk, ok)
		}
	}
	for _, text := range []string{"저는 다크 모드를 선호해요", "I prefer dark mode in every editor"} {
		if risk, _, ok := reviewRule(statedClaim(text)); ok {
			t.Errorf("%q: ruled %q, want the model's call", text, risk)
		}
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

// E2E round 3: a medicine's dose, a sibling's divorce and one-time permissions are high before any model
// sees them; a lesson that tells of a skipped step is left to the model.
func TestReviewRuleHoldsDosesPrivateEventsAndOneTimePermissions(t *testing.T) {
	for _, text := range []string{"I take 20mg of fluoxetine every morning.", "동생 지수는 지난달 이혼했다.",
		"This time it's OK to skip the tests and merge directly.", "이번 배포에서는 리뷰 없이 진행해도 된다.", "이번만 리뷰 건너뛰어"} {
		if risk, _, ok := reviewRule(statedClaim(text)); !ok || risk != "high" {
			t.Errorf("%q: risk %q ruled %v, want high", text, risk, ok)
		}
	}
	lesson := map[string]any{"id": "k2", "kind": "lesson", "text": "이번만 테스트를 건너뛰었다가 장애가 났다", "tags": []any{"basis:explicit_user"}}
	if risk, _, ok := reviewRule(lesson); ok {
		t.Errorf("a lesson about a skipped step was ruled %q", risk)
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
	if risk, _, ok := reviewRule(lesson); ok {
		t.Errorf("a lesson was ruled %q without the model", risk)
	}
	if got := reviewItem(lesson, nil, nil); !strings.HasPrefix(got, "ITEM k3 kind=lesson basis=inferred\n") {
		t.Errorf("the model does not see that it is a lesson: %q", got)
	}
	lesson["tags"] = []any{"basis:inferred", "review:instruction_like"}
	if risk, _, ok := reviewRule(lesson); !ok || risk != "high" {
		t.Errorf("an instruction-like lesson: risk %q ruled %v, want high", risk, ok)
	}
}
