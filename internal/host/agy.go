package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// Antigravity's program (agy) keeps its sign-in in the system's key store, or in a file where there is none. That
// file stays behind after a sign-out, so only the program itself knows whether it is signed in. Arkism never opens
// the file: it looks only at whether it is there and whether it changed.

const (
	agySignedInFor  = 15 * time.Minute // how long "signed in" stands before the program is asked again
	agySignedOutFor = 3 * time.Minute  // shorter: someone who just signed in waits for the app to see it
)

var (
	agyCheckTimeout = 8 * time.Second
	agyTokenFiles   = []string{"antigravity-oauth-token", "antigravity-oauth-token-unified"}
	agyVersionRe    = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)
	agyStatusSince  = [3]int{1, 5, 28} // the first version with `agy login --status`
)

// agySignIn is the program's last answer, kept in AgentsState so that neither the once-a-minute sync nor a hook
// starts the program every time.
type agySignIn struct {
	At       int64  `json:"at"`
	Exe      string `json:"exe"`   // the program asked: its path, size and time
	Home     string `json:"home"`  // and the home folder it ran with
	Files    string `json:"files"` // its sign-in files then: size and time
	Old      bool   `json:"old,omitempty"`
	SignedIn bool   `json:"signed_in"`
}

func agySignInFile() string { return filepath.Join(AgentsState, "agy-login.json") }

// AgySignedIn reports whether agy (exe), run with home as the home folder, is signed in. A program too old to say so
// is judged by its sign-in file, the only sign it gives.
func AgySignedIn(exe, home string) bool {
	now := agySignIn{At: time.Now().Unix(), Exe: exe + fileMark(exe), Home: home, Files: agyFileMarks(home)}
	var last agySignIn
	if raw, err := os.ReadFile(agySignInFile()); err != nil || json.Unmarshal(raw, &last) != nil || last.Home != home {
		last = agySignIn{}
	}
	stands := agySignedOutFor
	if last.SignedIn {
		stands = agySignedInFor
	}
	same := last.Exe == now.Exe
	if age := time.Duration(now.At-last.At) * time.Second; same && last.Files == now.Files && age >= 0 && age < stands {
		return last.SignedIn
	}
	if now.Old = last.Old; !same { // another program, or the same one after an update
		now.Old = agyTooOld(exe, home)
	}
	if now.Old {
		now.SignedIn = now.Files != ""
	} else if signedIn, answered := askAgySignIn(exe, home); answered {
		now.SignedIn = signedIn
	} else {
		now.SignedIn = last.SignedIn // no answer in time: what it said last stands until the next check
	}
	if raw, err := json.Marshal(now); err == nil && os.MkdirAll(AgentsState, 0o700) == nil {
		_ = AtomicWrite(agySignInFile(), string(raw))
	}
	return now.SignedIn
}

// ForgetAgySignIn makes the next AgySignedIn ask again: a run that was refused for its sign-in knows better.
func ForgetAgySignIn() { _ = os.Remove(agySignInFile()) }

// askAgySignIn runs `agy login --status`, whose exit code is the answer: 0 signed in, 1 not.
func askAgySignIn(exe, home string) (signedIn, answered bool) {
	err := runAgy(exe, home, nil, "login", "--status")
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return false, exit.ExitCode() == 1
	}
	return err == nil, err == nil
}

// agyTooOld reports a version from before `agy login --status`.
func agyTooOld(exe, home string) bool {
	var out []byte
	_ = runAgy(exe, home, &out, "--version")
	m := agyVersionRe.FindSubmatch(out)
	if m == nil {
		return false
	}
	for i, since := range agyStatusSince {
		if n, _ := strconv.Atoi(string(m[i+1])); n != since {
			return n < since
		}
	}
	return false
}

// runAgy runs one short command of agy; out, when given, takes what it printed.
func runAgy(exe, home string, out *[]byte, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), agyCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	env := ProxyEnv(EnvMap())
	env["ARKISM_CAPTURE_CHILD"] = "1"
	if home != Home {
		env["HOME"], env["USERPROFILE"] = home, home
	}
	cmd.Env = EnvList(env)
	cmd.WaitDelay = time.Second // a grandchild holding the pipe must not outlive the timeout
	QuietChild(cmd)
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if out != nil {
		*out = raw
	}
	return err
}

// ProxyEnv sends a CLI's run through PCProxy when one is set (CLI.Proxy).
func ProxyEnv(env map[string]string) map[string]string {
	if PCProxy != "" {
		env["HTTPS_PROXY"], env["HTTP_PROXY"], env["ALL_PROXY"] = PCProxy, PCProxy, PCProxy
	}
	return env
}

// agyFileMarks tells agy's sign-in files apart from an earlier look at them; "" when there are none.
func agyFileMarks(home string) string {
	marks := ""
	for _, name := range agyTokenFiles {
		if m := fileMark(filepath.Join(home, ".gemini", "antigravity-cli", name)); m != "" {
			marks += name + m
		}
	}
	return marks
}

// fileMark is a file's size and time as text, "" when it is not there.
func fileMark(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("|%d|%d;", st.Size(), st.ModTime().UnixNano())
}
