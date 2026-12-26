package capture

import (
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// 기억 추출 runs on whichever agent CLI this PC is signed in to, Claude Code first (host.Extractors;
// the server accepts a pick for any of them).
var extractors = host.Extractors

// extractorCLI is the CLI that runs model (claude when no other CLI's names match).
func extractorCLI(model string) string { return host.ExtractorCLI(model) }

// extractorState: "ready" (installed and signed in), "login_needed" or "missing".
func extractorState(cli string) string {
	row, _ := host.CLIByName(cli)
	exe := host.Bin(row.BinEnv, row.BinName)
	if cli == "claude" {
		exe = host.ClaudeBin
	}
	if _, err := exec.LookPath(exe); err != nil {
		return "missing"
	}
	if row.KeyEnv != "" && os.Getenv(row.KeyEnv) != "" {
		return "ready"
	}
	if login := host.CLILogins[cli]; login != "" && !exists(filepath.Join(host.Home, login)) || cli == "agy" && !host.AgySignedIn(exe, host.Home) {
		return "login_needed"
	}
	return "ready"
}

// extractorDefault is the first signed-in CLI's model; with none, Claude's (the app says what is missing).
func extractorDefault() string {
	for _, e := range extractors {
		if e.Model != "" && extractorState(e.CLI) == "ready" {
			return e.Model
		}
	}
	return extractors[0].Model
}

// ExtractorStatus is what `agents sync` reports for 기억 추출: the model that runs, its CLI and whether it can run, and each
// known CLI's state so the app can say which one to sign in to. That model is the pick in 설정 › 역할별 모델 (read with
// get), or this host's own when nothing is picked or the pick cannot run and this one answers for it (privateModel).
func ExtractorStatus(get func(path string, timeout time.Duration) (map[string]any, error)) host.Obj {
	clis := host.Obj{}
	for _, e := range extractors {
		clis.Set(e.CLI, extractorState(e.CLI))
	}
	if apiModel(capModel) { // the openai-compatible endpoint answers: no CLI to install or sign in to
		state := "ready"
		if !apiConfigured() {
			state = "not_configured"
		}
		return host.Obj{{Key: "model", Value: capModel}, {Key: "cli", Value: "api"}, {Key: "state", Value: state}, {Key: "clis", Value: clis}}
	}
	stateOf := func(model string) any {
		if state, ok := clis.Get(extractorCLI(model)); ok {
			return state
		}
		return extractorState(extractorCLI(model))
	}
	model, via := host.RoleModel(get, host.Scope(), "extract", capModel)
	state := stateOf(model)
	switch {
	case via == host.BillingAPI && state == "login_needed":
		state = "ready" // a stored key pays, not the login; a run without one says so itself (extractor_no_key)
	case via != host.BillingAPI && state != "ready" && stateOf(capModel) == "ready":
		model, state = capModel, "ready"
	}
	return host.Obj{{Key: "model", Value: model}, {Key: "cli", Value: extractorCLI(model)}, {Key: "state", Value: state}, {Key: "clis", Value: clis}}
}
