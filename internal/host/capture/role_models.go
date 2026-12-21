package capture

import (
	"cmp"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// fallbackModel maps a model picked in 설정 › 역할별 모델 to the default it replaced; privateModel retries with it.
// modelVia is how each picked model is billed (host.BillingEnv).
// shortcut: keyed by model name, so 기억 추출 and 반성·검토 picking one name under different billings share the last one;
// pass the role through llm if that pairing is ever needed.
var fallbackModel, modelVia = map[string]string{}, map[string]string{}

// useRoleModels swaps in the models picked in 설정 › 역할별 모델 (기억 추출, 반성·검토) for this run.
func useRoleModels() {
	var page map[string]any
	var err error
	read := false
	get := func(path string, timeout time.Duration) (map[string]any, error) { // one read for all roles
		if !read {
			read = true
			page, err = capGet(path, timeout)
		}
		return page, err
	}
	extract, reflect := RoleDefaults() // before the picks below replace them
	defer func() {
		if p, e := get(providersPath(), 15*time.Second); e == nil {
			publishRoleDefaults(p, extract, reflect)
		}
	}()
	// The review's fallback (Sonnet, under its Haiku default) also backs a pick, so the pick falls back to Sonnet.
	for _, r := range []struct {
		cur      *string
		role, fb string
	}{{&capModel, "extract", ""}, {&reflectModel, "reflect", ""}, {&reviewModel, "reflect", reviewFallback}} {
		if apiModel(*r.cur) {
			continue // an endpoint model the server's operator set (ARKISM_CAPTURE_MODEL=openai-compatible:...) is not swapped for a CLI pick
		}
		m, via := host.RoleModel(get, capScope(), r.role, *r.cur)
		if via != "" {
			modelVia[m] = via
		}
		if m != *r.cur {
			fallbackModel[m] = cmp.Or(r.fb, *r.cur)
			*r.cur = m
		}
	}
}

// reviewFallbackFor is the model that answers a review model cannot: the replaced default for a pick, else the
// built-in default's fallback (Sonnet; none when ARKISM_REVIEW_MODEL is set).
func reviewFallbackFor(model string) string {
	if def, ok := fallbackModel[model]; ok {
		return def
	}
	return reviewFallback
}

// claudeName is model as the generator records it: claude-<alias>, or the full id (or another CLI's model) as is.
func claudeName(model string) string {
	if strings.HasPrefix(model, "claude-") || apiModel(model) || extractorCLI(model) != "claude" {
		return model
	}
	return "claude-" + model
}

// ReflectModel is the 반성·검토 model this host runs with nothing picked.
func ReflectModel() string { return reflectModel }

// roleDefaultRe is what memoryd accepts in role_defaults: a value outside it is left out, so one odd model name
// never gets the whole providers report refused.
var roleDefaultRe = regexp.MustCompile(`^[A-Za-z0-9._:/ ,-]{0,120}$`)

func roleDefault(v string) string {
	if roleDefaultRe.MatchString(v) {
		return v
	}
	return ""
}

// RoleDefaults is what this host runs for 기억 추출 and 반성·검토 with nothing picked, as role_defaults carries them.
// extract is the extraction model, an endpoint model as openai-compatible:<model> (ARKISM_CAPTURE_MODEL). reflect is
// the reflection model, then after a comma the review model when the review runs another one: Haiku by default, or
// the endpoint model with ARKISM_REVIEW_PROVIDER=openai-compatible.
func RoleDefaults() (extract, reflect string) {
	reflect = reflectModel
	if review, _ := reviewCall(); review != "" && review != reflectModel {
		reflect += "," + review
	}
	return roleDefault(capModel), roleDefault(reflect)
}

// providersPath is GET /v1/providers for this host's scope, the read host.RolePick makes.
func providersPath() string {
	q := url.Values{}
	for k, v := range capScope() {
		if s, _ := v.(string); s != "" {
			q.Set(k, s)
		}
	}
	return "/v1/providers?" + q.Encode()
}

// publishRoleDefaults puts this host's 기억 추출 and 반성·검토 defaults into the providers record when it names others.
// The runner reports role_defaults from its own env, and on a server the app runs no runner beside the capture, so
// 설정 › 역할별 모델 kept naming a model these runs do not use (Claude Haiku while an endpoint model extracts).
// POST /v1/providers merges role_defaults per key, so only these two are sent: the runner's skill_summary and
// skill_scan stay, and memoryd's own roles are never stored. A server without role_defaults (older) is left alone.
// A refused write (no handoff:providers, an older server) is logged and the run goes on.
func publishRoleDefaults(page map[string]any, extract, reflect string) {
	providers, _ := page["providers"].(map[string]any)
	have, ok := providers["role_defaults"].(map[string]any)
	if !ok || have["extract"] == extract && have["reflect"] == reflect {
		return
	}
	next := map[string]string{}
	if extract != "" {
		next["extract"] = extract
	}
	if reflect != "" {
		next["reflect"] = reflect
	}
	if len(next) == 0 {
		return
	}
	if _, err := capPost("/v1/providers", map[string]any{"scope": capScope(), "role_defaults": next}, 15*time.Second); err != nil {
		fmt.Fprintf(roleLog, "Arkism role defaults not saved: %v\n", err)
	}
}

// roleLog is where a refused role_defaults write is told; tests replace it.
var roleLog io.Writer = os.Stderr

// useRoleModelsFor reads the picks for the commands that run a model.
func useRoleModelsFor(cmd string) {
	if cmd == "drain" || cmd == "reflect" || cmd == "review" {
		useRoleModels()
	}
}
