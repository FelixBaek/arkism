package prices

import "testing"

func TestNormalizeAndLookup(t *testing.T) {
	for in, want := range map[string]string{"opus 5.5": "claude-opus-5-5", "anthropic/claude-opus-5-5": "claude-opus-5-5",
		"openai/gpt-6.1-sol": "gpt-6.1-sol", "Sonnet 5": "claude-sonnet-5", "deepseek-v4-flash": "deepseek-v4-flash"} {
		if got := Normalize(in); got != want {
			t.Fatal(in, got)
		}
	}
	for _, m := range []string{"opus 5.5", "gpt-6.1-sol", "deepseek-v4-flash", "glm-5", "gemini-3-pro", "gemini-3.8-flash", "codex-mini"} {
		if _, ok := Of(m); !ok {
			t.Fatal("unpriced", m)
		}
	}
	if _, ok := Of("astra-2"); ok {
		t.Fatal("guessed a price")
	}
	if c, ok := Cost("opus 5.5", 1_000_000, 1_000_000); !ok || c != 24 {
		t.Fatal(c, ok)
	}
	if p, _ := Of("deepseek-v4-flash"); p.In >= 0.28 {
		t.Fatal("flash took the general row", p)
	}
}

func TestEstimateTokens(t *testing.T) {
	if EstimateTokens("") != 0 || EstimateTokens("abcd") != 1 || EstimateTokens("안녕하세요") != 5 || EstimateTokens("a") != 1 {
		t.Fatal(EstimateTokens("abcd"), EstimateTokens("안녕하세요"))
	}
}

// Input, output, 5-minute cache write and cache read as listed on the Anthropic pricing page on 2026-12-25.
func TestAnthropicListPrices(t *testing.T) {
	for model, want := range map[string]Price{
		"claude-fable-5-2": {8, 40, 10, .2}, "claude-mythos-5-2": {8, 40, 10, .2}, "claude-fable-5-1": {10, 50, 12.5, .25}, "claude-fable-5": {10, 50, 12.5, 1},
		"claude-opus-5-6": {4, 20, 5, .2}, "opus 5.6": {4, 20, 5, .2}, "claude-opus-5-5": {4, 20, 5, .2}, "claude-opus-5": {5, 25, 6.25, .5},
		"claude-opus-4-8": {5, 25, 6.25, .5}, "claude-opus-4-5-20251101": {5, 25, 6.25, .5},
		"claude-opus-4-1": {15, 75, 18.75, 1.5}, "claude-opus-4-1-20250805": {15, 75, 18.75, 1.5}, "claude-opus-4-20250514": {15, 75, 18.75, 1.5}, "opus 4": {15, 75, 18.75, 1.5},
		"claude-sonnet-5-6": {2, 10, 2.5, .1}, "claude-sonnet-5-5": {2, 10, 2.5, .1}, "claude-sonnet-5": {2, 10, 2.5, .2}, "claude-sonnet-4-6": {3, 15, 3.75, .3},
		"claude-haiku-5-5": {.1, .5, .125, .01}, "claude-haiku-4-5-20251001": {1, 5, 1.25, .1},
	} {
		if got, ok := Of(model); !ok || got != want {
			t.Error(model, got, want)
		}
	}
}
