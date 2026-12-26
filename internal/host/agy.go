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
	"slices"
	"strconv"
	"strings"
	"time"
)

// Antigravity's program (agy) keeps its sign-in in the system's key store, or in a file where there is none, and only
// the program itself knows whether what is there still holds. Arkism never opens the file: it looks only at whether it
// is there and whether it changed. A sign-in made in an SSH session goes to a store of its own, which agy opens only in
// such a session; a service is in none, so it is asked both ways and then run the way that found the sign-in (AgyEnv).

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

// AntigravityHere reports whether Antigravity (its app, CLI or IDE) has been used with home as the home folder.
func AntigravityHere(home string) bool { _, here := geminiFolder(home); return here }

// GeminiCLIHere reports the same for Gemini CLI. Antigravity keeps its files in the same ~/.gemini, so the folder
// alone says nothing any more: with only Antigravity's files in it, Gemini CLI is not here.
func GeminiCLIHere(home string) bool { cli, _ := geminiFolder(home); return cli }

// geminiFolder tells whose files are in home's .gemini folder. Files both programs read count for neither.
func geminiFolder(home string) (geminiCLI, antigravity bool) {
	entries, err := os.ReadDir(filepath.Join(home, ".gemini"))
	if err != nil {
		return false, false
	}
	for _, e := range entries {
		switch name := e.Name(); {
		case strings.HasPrefix(name, "antigravity"):
			antigravity = true
		case !slices.Contains([]string{"config", "skills", "GEMINI.md", "AGENTS.md", ".DS_Store"}, name):
			geminiCLI = true
		}
	}
	return geminiCLI || !antigravity, antigravity
}

// agySignIn is the program's last answer, kept in AgentsState so that neither the once-a-minute sync nor a hook
// starts the program every time.
type agySignIn struct {
	At       int64  `json:"at"`
	Exe      string `json:"exe"`   // the program asked: its path, size and time
	Home     string `json:"home"`  // and the home folder it ran with
	Files    string `json:"files"` // its sign-in files then: size and time
	Old      bool   `json:"old,omitempty"`
	SignedIn bool   `json:"signed_in"`
	SSH      bool   `json:"ssh,omitempty"` // the sign-in is the one of an SSH session
}

func agySignInFile() string { return filepath.Join(AgentsState, "agy-login.json") }

func keptAgySignIn() (last agySignIn) {
	raw, err := os.ReadFile(agySignInFile())
	if err != nil || json.Unmarshal(raw, &last) != nil {
		return agySignIn{}
	}
	return last
}

// AgySignedIn reports whether agy (exe), run with home as the home folder, is signed in. A program too old to say so
// is judged by its sign-in file, the only sign it gives.
func AgySignedIn(exe, home string) bool {
	now := agySignIn{At: time.Now().Unix(), Exe: exe + fileMark(exe), Home: home, Files: agyFileMarks(home)}
	last := keptAgySignIn()
	if last.Home != home {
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
	} else if signedIn, ssh, answered := askAgySignIn(exe, home, last.SSH); answered {
		now.SignedIn, now.SSH = signedIn, ssh
	} else {
		now.SignedIn, now.SSH = last.SignedIn, last.SSH // no answer in time: what it said last stands until the next check
	}
	keepAgySignIn(now)
	return now.SignedIn
}

func keepAgySignIn(now agySignIn) {
	if raw, err := json.Marshal(now); err == nil && os.MkdirAll(AgentsState, 0o700) == nil {
		_ = AtomicWrite(agySignInFile(), string(raw))
	}
}

// ForgetAgySignIn makes the next AgySignedIn ask again: a run that was refused for its sign-in knows better.
func ForgetAgySignIn() { _ = os.Remove(agySignInFile()) }

// AskAgySignInAgain does so for a person who just signed in and presses the refresh button. The last answer stays, for
// a program that does not answer in time.
func AskAgySignInAgain() {
	if last := keptAgySignIn(); last.At != 0 {
		last.At = 0
		keepAgySignIn(last)
	}
}

// askAgySignIn runs `agy login --status`, whose exit code is the answer: 0 signed in, 1 not. The way that found the
// sign-in last time (ssh) is asked first, then the other.
func askAgySignIn(exe, home string, ssh bool) (signedIn, inSSH, answered bool) {
	for _, way := range []bool{ssh, !ssh} {
		err := runAgy(exe, home, way, nil, "login", "--status")
		if err == nil {
			return true, way, true
		}
		if exit := new(exec.ExitError); !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return false, false, false
		}
	}
	return false, false, true
}

// Google does not offer Gemini everywhere and refuses every run where it does not. No try and no other account changes
// that, only another place, so Arkism keeps it: roles go on with the model that ran before the pick, and one run a day
// asks again.

// GeminiRefused is what a person is told then, here and in the app (i18n.js).
const GeminiRefused = "이 컴퓨터가 있는 지역에서는 Google이 Gemini를 막고 있어요."

const agyRefusedFor = 24 * time.Hour

var geminiRefusedRe = regexp.MustCompile(`(?i)\buser location is not supported\b`)

// IsGeminiRefused reports whether said, the error of a run, is Google's refusal of this computer's place.
func IsGeminiRefused(said string) bool { return geminiRefusedRe.MatchString(said) }

func agyRefusedFile() string { return filepath.Join(AgentsState, "agy-region.json") }

// NoteAgyRefused keeps that Google refused agy here, or that a run got through.
func NoteAgyRefused(refused bool) {
	if !refused {
		_ = os.Remove(agyRefusedFile())
	} else if os.MkdirAll(AgentsState, 0o700) == nil {
		_ = AtomicWrite(agyRefusedFile(), "{}")
	}
}

// AgyRefused reports that Google refused the last run of agy here, and whether that was today: then none is started.
func AgyRefused() (refused, today bool) {
	st, err := os.Stat(agyRefusedFile())
	if err != nil {
		return false, false
	}
	age := time.Since(st.ModTime())
	return true, age > -time.Minute && age < agyRefusedFor
}

// AskAgyAgain lets the next run start although Google refused one today: a person wants to know whether it works now.
func AskAgyAgain() {
	old := time.Now().Add(-agyRefusedFor)
	_ = os.Chtimes(agyRefusedFile(), old, old)
}

// agyTooOld reports a version from before `agy login --status`.
func agyTooOld(exe, home string) bool {
	var out []byte
	_ = runAgy(exe, home, false, &out, "--version")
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

// AgyEnv makes env the one agy finds its sign-in with, as the last AgySignedIn found it.
func AgyEnv(env map[string]string) map[string]string { return agyEnv(env, keptAgySignIn().SSH) }

func agyEnv(env map[string]string, ssh bool) map[string]string {
	for _, k := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		delete(env, k)
	}
	if ssh {
		env["SSH_CONNECTION"] = "127.0.0.1 22 127.0.0.1 22"
	}
	return env
}

// RunAgy runs one short command of agy with its sign-in; out, when given, takes what it printed.
func RunAgy(exe, home string, out *[]byte, args ...string) error {
	return runAgy(exe, home, keptAgySignIn().SSH, out, args...)
}

func runAgy(exe, home string, ssh bool, out *[]byte, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), agyCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	env := agyEnv(EnvMap(), ssh)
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
