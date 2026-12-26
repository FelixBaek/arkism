// Package doctor is `arkism doctor`: a read-only health check of this computer's Arkism
// client (app or server connection, agent hooks and MCP entries, model CLIs, capture queues, what
// was not delivered, capture settings, disk), with `--fix` for the safe repairs: re-running the
// agent installer, moving failed capture jobs back into the spool and sending the waiting ones
// without further delay. It never prints tokens or message text.
package doctor

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/host/capture"
	"github.com/FelixBaek/arkism/internal/host/skills"
)

const usage = `usage: arkism doctor [--json] [--fix]
  --json  print the report as JSON
  --fix   re-run the agent installer, retry failed and waiting capture jobs now, then check again
exit code: 0 when nothing failed, 1 when a check failed, 2 on bad arguments`

// Status values of a check.
const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
)

// diskWarnBytes is the free space below which the app data volume is reported.
const diskWarnBytes = 2 << 30

// Check is one diagnosis.
type Check struct {
	ID      string         `json:"id"`
	Status  string         `json:"status"`
	Message string         `json:"message"`
	Fix     string         `json:"fix,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

// Action is one repair --fix made.
type Action struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// Report is the whole result.
type Report struct {
	OK      bool           `json:"ok"`
	Summary map[string]int `json:"summary"`
	Checks  []Check        `json:"checks"`
	Fixes   []Action       `json:"fixes,omitempty"`
}

// env is everything the checks read from the computer; tests build their own.
type env struct {
	home     string
	connPath string // the app's agents.json
	// managedClient is the stdio client a managed desktop's MCP settings name instead of the
	// installed one (refresh-managed-agent-client keeps it current); empty where there is none.
	managedClient string
	// serverClient is the client of a server install (ARKISM_SERVER_BIN); empty where there is none.
	// Agents on that computer, and PC agents over SSH, run this path instead of the installed one.
	serverClient string
	serverNames  []string // every path an agent there may name for it
	stateDir     string   // the folder that holds the capture state of a server's hooks
	serverURL    string   // the API a server's hooks use
	// serverDoctor is the report of the server that a PC's agents reach over SSH.
	serverDoctor func() ([]byte, error)
	goos         string
	lookPath     func(string) (string, error)
	http         *http.Client
	freeBytes    func(dir string) (uint64, error)
	runInstall   func() (skipped []string, err error) // skipped: settings files the installer left alone
	// offlineWrites counts what agents wrote that is still on this computer; nil leaves it out.
	offlineWrites func() (skills.OfflineWrites, error)
	// agy is the state of Antigravity's program; nil leaves it out.
	agy func() (installed, signedIn, refused bool)
}

func defaultEnv() *env {
	exe, _ := os.Executable()
	server := append(serverClients(exe), "") // never without a first one: empty on a PC
	return &env{
		home:          host.Home,
		connPath:      host.AppConnectionPath(host.Home),
		managedClient: managedClient(host.Home),
		serverClient:  server[0],
		serverNames:   server,
		stateDir:      host.Env("ARKISM_PC_STATE", filepath.Join(host.Home, ".local", "state")),
		serverURL:     host.BaseURL,
		serverDoctor:  capture.ServerDoctor,
		goos:          runtime.GOOS,
		lookPath:      exec.LookPath,
		http:          &http.Client{Timeout: 2 * time.Second},
		freeBytes:     freeBytes,
		runInstall:    runInstaller,
		offlineWrites: skills.CountOfflineWrites,
		agy:           agyState,
	}
}

func agyState() (installed, signedIn, refused bool) {
	exe := host.Bin("ARKISM_AGY_BIN", "agy")
	if _, err := exec.LookPath(exe); err != nil {
		return false, false, false
	}
	refused, _ = host.AgyRefused()
	return true, host.AgySignedIn(exe, host.Home), refused
}

// managedClient is the managed desktop's MCP client, beside the app's data folder (Windows only).
func managedClient(home string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	local := host.Env("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	return filepath.Join(local, "dev.arkism.desktop", "managed-agent-client", "arkism.exe")
}

// installedServerClient is where a server install has its client; tests replace it.
var installedServerClient = "/srv/arkism/bin/arkism"

// serverClients are the paths of the server install's client on this computer, none on a PC: ARKISM_SERVER_BIN, the
// usual path, and a small script beside the running program exe that starts it (arkism and arkism.bin). An agent may
// name any of them: exe has its symlinks resolved, the path in the settings may go through one.
func serverClients(exe string) (paths []string) {
	usable := func(path string) bool { return filepath.IsAbs(path) && isFile(path) }
	set, ok := os.LookupEnv("ARKISM_SERVER_BIN")
	if runtime.GOOS == "windows" || ok && !usable(set) { // on a PC the variable names a path of its server
		return nil
	}
	script, isScript := strings.CutSuffix(exe, ".bin")
	for _, path := range []string{set, installedServerClient, script} {
		if usable(path) && (path != script || isScript) && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

// runInstaller runs `arkism install-arkism` as a child; of its output only the skipped files are kept.
func runInstaller() ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	out, err := exec.Command(exe, "install-arkism").Output()
	var summary struct {
		Skipped []string `json:"skipped"`
	}
	_ = json.Unmarshal(out, &summary)
	return summary.Skipped, err
}

func (e *env) folder() string { return filepath.Join(e.home, ".config", "arkism") }

func (e *env) client() string {
	if e.goos == "windows" {
		return filepath.Join(e.folder(), "arkism.exe")
	}
	return filepath.Join(e.folder(), "arkism")
}

// run is every check in report order.
func (e *env) run() []Check {
	var out []Check
	out = append(out, e.checkConnection()...)
	out = append(out, e.checkClient())
	out = append(out, e.checkAgents()...)
	out = append(out, e.checkCLIs()...)
	out = append(out, e.checkQueues()...)
	out = append(out, e.checkOutbox()...)
	out = append(out, e.checkOfflineWrites()...)
	out = append(out, e.checkExpired()...)
	out = append(out, e.checkSettings())
	out = append(out, e.checkDisk())
	return out
}

func report(checks []Check, fixes []Action) Report {
	r := Report{OK: true, Summary: map[string]int{OK: 0, Warn: 0, Fail: 0}, Checks: checks, Fixes: fixes}
	for _, c := range checks {
		r.Summary[c.Status]++
		if c.Status == Fail {
			r.OK = false
		}
	}
	return r
}

// unlinked names what the client and agent checks found broken: 클라이언트 for the client, else the agent.
func unlinked(checks []Check) (names []string) {
	for _, c := range checks {
		if name, ok := strings.CutPrefix(c.ID, "agent."); c.Status != OK && ok && c.Details["disabled"] == nil {
			names = append(names, name)
		} else if c.Status != OK && c.ID == "client" {
			names = append(names, "클라이언트")
		}
	}
	return names
}

// reinstall runs the agent installer and reports, of what was broken, what it repaired and what it could not. The
// installer goes over every agent, so a file it left alone counts as a failure only where the agent is still broken.
func (e *env) reinstall(broken []string) (actions []Action) {
	skipped, err := e.runInstall()
	left := unlinked(append([]Check{e.checkClient()}, e.checkAgents()...))
	var repaired, stuck, other []string
	for _, name := range broken {
		if !slices.Contains(left, name) {
			repaired = append(repaired, name)
		}
	}
	for _, path := range skipped {
		if rel, relErr := filepath.Rel(e.home, path); relErr == nil && filepath.IsLocal(rel) {
			path = "~/" + filepath.ToSlash(rel)
		}
		if slices.ContainsFunc(left, func(name string) bool { return strings.HasPrefix(path, "~/."+name) }) {
			stuck = append(stuck, path)
		} else {
			other = append(other, path)
		}
	}
	if len(repaired) > 0 {
		actions = append(actions, Action{"fix.install", OK, "에이전트 설치(install-arkism)를 다시 실행해 고쳤습니다: " + strings.Join(repaired, ", ")})
	}
	if len(stuck) > 0 {
		actions = append(actions, Action{"fix.install", Fail, "고칠 수 없는 설정 파일은 그대로 두었습니다. 직접 고친 뒤 다시 실행하세요: " + strings.Join(stuck, ", ")})
	} else if err != nil && len(skipped) == 0 {
		actions = append(actions, Action{"fix.install", Fail, "에이전트 설치 재실행 실패: " + errCode(err)})
	} else if len(left) > 0 {
		actions = append(actions, Action{"fix.install", Fail, "에이전트 설치(install-arkism)를 다시 실행했지만 고쳐지지 않았습니다: " + strings.Join(left, ", ")})
	}
	if len(other) > 0 {
		actions = append(actions, Action{"fix.skipped", Warn, "바꾸지 않고 그대로 둔 설정 파일이 있습니다. Arkism을 이으려면 형식이나 같은 이름의 항목을 확인하세요: " + strings.Join(other, ", ")})
	}
	return actions
}

// fix applies the safe repairs the checks call for.
func (e *env) fix(checks []Check) []Action {
	var actions []Action
	broken := unlinked(checks)
	if len(broken) > 0 && e.serverClient != "" {
		// The installer connects a PC's agents over SSH; here it would replace working server settings.
		actions = append(actions, Action{"fix.install", Warn, "서버 컴퓨터에서는 에이전트 설정을 자동으로 바꾸지 않습니다"})
	} else if len(broken) > 0 {
		actions = append(actions, e.reinstall(broken)...)
	}
	for _, q := range e.queues() {
		if n, err := resend(q.dir); err != nil {
			actions = append(actions, Action{"fix.resend." + q.origin, Fail, "기다리는 건을 다시 보내지 못했습니다: " + errCode(err)})
		} else if n > 0 {
			actions = append(actions, Action{"fix.resend." + q.origin, OK, fmt.Sprintf("기다리던 %d건을 바로 다시 보내게 했습니다", n)})
		}
		moved, skipped, err := requeue(q.dir)
		if moved == 0 && skipped == 0 && err == nil {
			continue
		}
		a := Action{"fix.requeue." + q.origin, OK, fmt.Sprintf("실패 %d건을 다시 대기열로 옮겼습니다", moved)}
		if skipped > 0 {
			a.Message += fmt.Sprintf(" (같은 이름이 대기열에 있어 %d건 건너뜀)", skipped)
		}
		if err != nil {
			a.Status, a.Message = Fail, a.Message+"; 오류: "+errCode(err)
		}
		actions = append(actions, a)
	}
	if len(actions) == 0 {
		actions = append(actions, Action{"fix.none", OK, "고칠 항목이 없습니다"})
	}
	return actions
}

// errCode is an error without paths or output: an exit code or a short kind.
func errCode(err error) string {
	if ee, ok := err.(*exec.ExitError); ok {
		return fmt.Sprintf("exit %d", ee.ExitCode())
	}
	if os.IsPermission(err) {
		return "permission_denied"
	}
	if os.IsNotExist(err) {
		return "not_found"
	}
	return "io_error"
}

func doctorMain(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	return runMain(defaultEnv(), args, stdout, stderr)
}

func runMain(e *env, args []string, stdout, stderr io.Writer) int {
	asJSON, doFix := false, false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--fix":
			doFix = true
		case "-h", "--help", "help":
			fmt.Fprintln(stdout, usage)
			return 0
		default:
			fmt.Fprintln(stderr, usage)
			return 2
		}
	}
	checks := e.run()
	var fixes []Action
	if doFix {
		fixes = e.fix(checks)
		checks = e.run()
	}
	r := report(checks, fixes)
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(r)
	} else {
		writeText(stdout, r)
	}
	if !r.OK {
		return 1
	}
	return 0
}

var labels = map[string]string{OK: "정상", Warn: "주의", Fail: "실패"}

func writeText(w io.Writer, r Report) {
	fmt.Fprintln(w, "Arkism 진단")
	for _, c := range r.Checks {
		fmt.Fprintf(w, "[%s] %s: %s\n", labels[c.Status], c.ID, c.Message)
		if c.Status != OK && c.Fix != "" {
			fmt.Fprintf(w, "       해결: %s\n", c.Fix)
		}
	}
	if len(r.Fixes) > 0 {
		fmt.Fprintln(w, "수리")
		for _, a := range r.Fixes {
			fmt.Fprintf(w, "[%s] %s: %s\n", labels[a.Status], a.ID, a.Message)
		}
	}
	fmt.Fprintf(w, "정상 %d · 주의 %d · 실패 %d\n", r.Summary[OK], r.Summary[Warn], r.Summary[Fail])
}

func init() { host.Register("doctor", doctorMain) }
