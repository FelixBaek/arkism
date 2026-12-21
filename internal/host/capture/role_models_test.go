package capture

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

// 설정 › 역할별 모델 names what these runs use with nothing picked: an endpoint model the operator set for extraction
// and review, not the Claude default the runner's env would give; the capture puts it into the record itself.
func TestRoleDefaultsNameTheModelsThisHostRuns(t *testing.T) {
	capFake(t)
	c, r, v := capModel, reflectModel, reviewModel
	t.Cleanup(func() { capModel, reflectModel, reviewModel = c, r, v })
	t.Setenv("ARKISM_CONFIG", filepath.Join(t.TempDir(), "none.env"))
	t.Setenv("ARKISM_REVIEW_PROVIDER", "")
	capModel, reflectModel, reviewModel = "haiku", "sonnet", "haiku"
	if e, rf := RoleDefaults(); e != "haiku" || rf != "sonnet,haiku" {
		t.Fatal("built-in defaults", e, rf)
	}
	reviewModel = "sonnet"
	if _, rf := RoleDefaults(); rf != "sonnet" {
		t.Fatal("one model for both", rf)
	}
	capModel = "openai-compatible:gpt-6-luna"
	t.Setenv("ARKISM_REVIEW_PROVIDER", "openai-compatible")
	t.Setenv("ARKISM_REVIEW_MODEL", "gpt-6-luna")
	if e, rf := RoleDefaults(); e != "openai-compatible:gpt-6-luna" || rf != "sonnet,openai-compatible:gpt-6-luna" {
		t.Fatal("endpoint models", e, rf)
	}
	capModel = "opus[1m]" // memoryd refuses this in role_defaults: left out, the rest of the report still goes
	if e, _ := RoleDefaults(); e != "" {
		t.Fatal("unsafe value kept", e)
	}
	capModel = "openai-compatible:gpt-6-luna"

	var posts []map[string]any
	capPost = func(path string, body any, _ time.Duration) (map[string]any, error) {
		if path != "/v1/providers" {
			t.Fatal("unexpected post", path)
		}
		posts = append(posts, body.(map[string]any))
		return map[string]any{}, nil
	}
	stored := map[string]any{"extract": "haiku", "reflect": "haiku", "skill_summary": "basic", "skill_scan": "spector", "embed": "none", "route_judge": "fixed"}
	capGet = func(string, time.Duration) (map[string]any, error) {
		return map[string]any{"providers": map[string]any{"role_defaults": stored}}, nil
	}
	useRoleModels() // nothing picked: the endpoint models stay, and the record learns them
	if capModel != "openai-compatible:gpt-6-luna" || len(posts) != 1 {
		t.Fatal("published", capModel, posts)
	}
	got := posts[0]["role_defaults"].(map[string]string)
	want := map[string]string{"extract": "openai-compatible:gpt-6-luna", "reflect": "sonnet,openai-compatible:gpt-6-luna"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("role_defaults", got) // only its own two: memoryd merges per key (TestProvidersReportMergesRoleDefaults)
	}
	stored["extract"], stored["reflect"] = want["extract"], want["reflect"]
	useRoleModels()
	if len(posts) != 1 {
		t.Fatal("posted again with nothing to change", posts)
	}
	var logged strings.Builder
	keepLog := roleLog
	t.Cleanup(func() { roleLog = keepLog })
	roleLog = &logged
	capPost = func(string, any, time.Duration) (map[string]any, error) {
		return nil, errors.New("HTTP 403 access_denied")
	}
	stored["extract"] = "haiku"
	useRoleModels() // a refused write is told, not swallowed, and the run goes on
	if !strings.Contains(logged.String(), "role defaults not saved: HTTP 403") || capModel != "openai-compatible:gpt-6-luna" {
		t.Fatal("refusal", logged.String())
	}
	capPost = func(path string, body any, _ time.Duration) (map[string]any, error) {
		posts = append(posts, body.(map[string]any))
		return map[string]any{}, nil
	}
	capGet = func(string, time.Duration) (map[string]any, error) { // an older server: no role_defaults to correct
		return map[string]any{"providers": map[string]any{}}, nil
	}
	stored["extract"] = "haiku"
	useRoleModels()
	if len(posts) != 1 {
		t.Fatal("posted to an older server", posts)
	}
}
