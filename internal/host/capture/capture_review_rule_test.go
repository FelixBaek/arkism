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
