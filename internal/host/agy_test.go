package host

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// agyStandIn is a stand-in for agy that notes each start; the files next to it say what it answers.
func agyStandIn(t *testing.T, version string) (exe string, starts func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	dir := t.TempDir()
	oldHome, oldState, oldProxy := Home, AgentsState, PCProxy
	Home, AgentsState, PCProxy = filepath.Join(dir, "home"), filepath.Join(dir, "state"), ""
	t.Cleanup(func() { Home, AgentsState, PCProxy = oldHome, oldState, oldProxy })
	exe = filepath.Join(dir, "agy")
	script := `#!/bin/sh
echo "$* captured=$ARKISM_CAPTURE_CHILD proxy=$HTTPS_PROXY" >> "` + dir + `/starts"
if [ "$1" = --version ]; then echo "` + version + `"; exit 0; fi
if [ -e "` + dir + `/slow" ]; then exec sleep 30; fi
if [ -e "` + dir + `/in" ]; then echo "Signed in"; exit 0; fi
echo "Error: not signed in; run 'agy login' to sign in" >&2; exit 1
`
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe, func() string {
		raw, _ := os.ReadFile(filepath.Join(dir, "starts"))
		_ = os.Remove(filepath.Join(dir, "starts"))
		return string(raw)
	}
}

func put(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// age makes the kept answer older by d.
func age(t *testing.T, d time.Duration) {
	t.Helper()
	raw, err := os.ReadFile(agySignInFile())
	if err != nil {
		t.Fatal(err)
	}
	m, err := loadsObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := Int(m["at"])
	m["at"] = at - int64(d/time.Second)
	put(t, agySignInFile(), MustDumps(m, DumpOpts{}), 0o600)
}

func loadsObject(raw []byte) (map[string]any, error) {
	v, err := Loads(string(raw))
	m, _ := v.(map[string]any)
	return m, err
}

// The program says whether it is signed in. A sign-in file that stayed behind after a sign-out says nothing, and it
// is never opened.
func TestAgySignedInIsWhatTheProgramSays(t *testing.T) {
	exe, starts := agyStandIn(t, "1.6.4")
	token := filepath.Join(Home, ".gemini/antigravity-cli/antigravity-oauth-token-unified")
	put(t, token, "secret", 0o000) // unreadable: opening it would fail
	if AgySignedIn(exe, Home) {
		t.Fatal("the leftover file counted as a sign-in")
	}
	if got := starts(); got != "--version captured=1 proxy=\nlogin --status captured=1 proxy=\n" {
		t.Fatalf("starts: %q", got)
	}
	// Asked again within the minute, it is not started again.
	if AgySignedIn(exe, Home) || starts() != "" {
		t.Fatal("the kept answer was not used")
	}
	// The sign-in writes the file anew: the change is seen at once.
	put(t, filepath.Join(filepath.Dir(exe), "in"), "", 0o600)
	if err := os.Remove(token); err != nil {
		t.Fatal(err)
	}
	put(t, token, "another", 0o000)
	if !AgySignedIn(exe, Home) || starts() != "login --status captured=1 proxy=\n" {
		t.Fatal("the new sign-in was not seen")
	}
	if !AgySignedIn(exe, Home) || starts() != "" {
		t.Fatal("the kept answer was not used")
	}
}

// With a key store there is no file to watch, so the answer is asked for again after a while, sooner while signed out.
func TestAgySignInIsAskedAgainAfterAWhile(t *testing.T) {
	exe, starts := agyStandIn(t, "1.6.4")
	in := filepath.Join(filepath.Dir(exe), "in")
	if AgySignedIn(exe, Home) {
		t.Fatal("signed out")
	}
	put(t, in, "", 0o600)
	age(t, agySignedOutFor)
	starts()
	if !AgySignedIn(exe, Home) || starts() == "" {
		t.Fatal("a signed-out answer must not stand longer")
	}
	age(t, agySignedOutFor) // signed in stands longer
	if !AgySignedIn(exe, Home) || starts() != "" {
		t.Fatal("asked again too soon")
	}
	if err := os.Remove(in); err != nil {
		t.Fatal(err)
	}
	ForgetAgySignIn() // a run was refused
	if AgySignedIn(exe, Home) {
		t.Fatal("the sign-out was not seen")
	}
	// The time went backwards (a clock set back): the kept answer is not trusted for hours.
	put(t, in, "", 0o600)
	age(t, -time.Hour)
	if !AgySignedIn(exe, Home) {
		t.Fatal("an answer from the future still stood")
	}
}

// A program that does not answer in time changes nothing: the last answer stands, and without one it is not signed in.
func TestAgySignInWithoutAnAnswer(t *testing.T) {
	exe, _ := agyStandIn(t, "1.6.4")
	old := agyCheckTimeout
	agyCheckTimeout = 200 * time.Millisecond
	t.Cleanup(func() { agyCheckTimeout = old })
	dir := filepath.Dir(exe)
	put(t, filepath.Join(dir, "slow"), "", 0o600)
	put(t, filepath.Join(Home, ".gemini/antigravity-cli/antigravity-oauth-token"), "x", 0o600)
	if AgySignedIn(exe, Home) {
		t.Fatal("no answer counted as a sign-in")
	}
	agyCheckTimeout = old
	if err := os.Remove(filepath.Join(dir, "slow")); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "in"), "", 0o600)
	ForgetAgySignIn()
	if !AgySignedIn(exe, Home) {
		t.Fatal("signed in")
	}
	put(t, filepath.Join(dir, "slow"), "", 0o600)
	agyCheckTimeout = 200 * time.Millisecond
	age(t, agySignedInFor)
	if !AgySignedIn(exe, Home) {
		t.Fatal("a slow program read as a sign-out")
	}
}

// A version from before the command has only its file to go by.
func TestAnOldAgyIsJudgedByItsFile(t *testing.T) {
	exe, starts := agyStandIn(t, "agy version 1.5.27")
	if AgySignedIn(exe, Home) {
		t.Fatal("no file")
	}
	put(t, filepath.Join(Home, ".gemini/antigravity-cli/antigravity-oauth-token"), "x", 0o600)
	if !AgySignedIn(exe, Home) {
		t.Fatal("its file is there")
	}
	if got := starts(); strings.Contains(got, "login") {
		t.Fatalf("an old program was asked: %q", got)
	}
	// The program updates itself: from then on it is asked.
	raw, _ := os.ReadFile(exe)
	put(t, exe, strings.Replace(string(raw), "1.5.27", "1.5.28 ", 1), 0o755)
	if AgySignedIn(exe, Home) || !strings.Contains(starts(), "login --status") {
		t.Fatal("the updated program was not asked")
	}
}

func TestAgyRunsThroughThePCProxy(t *testing.T) {
	exe, starts := agyStandIn(t, "1.6.4")
	PCProxy = "socks5://127.0.0.1:18080"
	AgySignedIn(exe, Home)
	if got := starts(); !strings.Contains(got, "login --status captured=1 proxy=socks5://127.0.0.1:18080") {
		t.Fatal(got)
	}
}
