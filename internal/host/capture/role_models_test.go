package capture

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// 설정 › 역할별 모델: 기억 추출 and 반성·검토 run the picked models, and the default answers when a pick cannot.
func TestRoleModelsArePickedAndFallBack(t *testing.T) {
	capFake(t)
	c, r, v, fb := capModel, reflectModel, reviewModel, fallbackModel
	t.Cleanup(func() { capModel, reflectModel, reviewModel, fallbackModel = c, r, v, fb })
	capModel, reflectModel, reviewModel, fallbackModel = "haiku", "sonnet", "sonnet", map[string]string{}
	reads := 0
	capGet = func(path string, _ time.Duration) (map[string]any, error) {
		reads++
		if !strings.HasPrefix(path, "/v1/providers?") {
			return nil, errors.New("unexpected " + path)
		}
		return map[string]any{"providers": map[string]any{"roles": map[string]any{"extract": map[string]any{"model": "haiku 4.5", "provider": "anthropic"}}}}, nil
	}
	useRoleModels()
	if capModel != "claude-haiku-4-5" || reflectModel != "sonnet" || reads != 1 || claudeName(capModel) != "claude-haiku-4-5" || claudeName("sonnet") != "claude-sonnet" {
		t.Fatal(capModel, reflectModel, reads)
	}
	tried := []string{}
	llm = func(_, _, model string, _ time.Duration, _, _ string) (any, error) {
		tried = append(tried, model)
		if model == "claude-haiku-4-5" {
			return nil, errors.New("no such model here")
		}
		return []any{}, nil
	}
	if _, err := privateModel("system", "user", capModel, time.Second, "{}", "claims"); err != nil || strings.Join(tried, ",") != "claude-haiku-4-5,haiku" {
		t.Fatal(tried, err)
	}
}

// 기억 검토 runs Haiku with nothing picked and Sonnet answers when it fails; a 반성·검토 pick also falls back to Sonnet,
// and ARKISM_REVIEW_MODEL set in env stands alone.
func TestReviewDefaultsToHaikuAndFallsBackToSonnet(t *testing.T) {
	capFake(t)
	r, v, vf, fb := reflectModel, reviewModel, reviewFallback, fallbackModel
	t.Cleanup(func() { reflectModel, reviewModel, reviewFallback, fallbackModel = r, v, vf, fb })
	t.Setenv("ARKISM_REVIEW_MODEL", "")
	os.Unsetenv("ARKISM_REVIEW_MODEL")
	if envFallback("ARKISM_REVIEW_MODEL", "sonnet") != "sonnet" || host.Env("ARKISM_REVIEW_MODEL", "haiku") != "haiku" {
		t.Fatal("built-in review default")
	}
	t.Setenv("ARKISM_REVIEW_MODEL", "opus")
	if envFallback("ARKISM_REVIEW_MODEL", "sonnet") != "" {
		t.Fatal("an env pick must not be swapped")
	}
	reflectModel, reviewModel, reviewFallback, fallbackModel = "sonnet", "haiku", "sonnet", map[string]string{}
	tried := []string{}
	llm = func(_, _, model string, _ time.Duration, _, _ string) (any, error) {
		tried = append(tried, model)
		if model != "sonnet" {
			return nil, errors.New("model unavailable")
		}
		return []any{}, nil
	}
	review := func() string {
		tried = nil
		_, _ = privateModelOr("s", "u", reviewModel, reviewFallbackFor(reviewModel), time.Second, "{}", "decisions")
		return strings.Join(tried, ",")
	}
	if got := review(); got != "haiku,sonnet" {
		t.Fatal("default", got)
	}
	capGet = func(string, time.Duration) (map[string]any, error) {
		return map[string]any{"providers": map[string]any{"roles": map[string]any{"reflect": map[string]any{"model": "opus", "provider": "anthropic"}}}}, nil
	}
	useRoleModels()
	if got := review(); reviewModel != "opus" || got != "opus,sonnet" {
		t.Fatal("pick", reviewModel, got)
	}
	reviewModel, reviewFallback, fallbackModel = "opus", "", map[string]string{}
	if got := review(); got != "opus" {
		t.Fatal("env pick", got)
	}
}
