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
	oldHome, oldState := Home, AgentsState
	Home, AgentsState = filepath.Join(dir, "home"), filepath.Join(dir, "state")
	t.Cleanup(func() { Home, AgentsState = oldHome, oldState })
	for _, k := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	exe = filepath.Join(dir, "agy")
	script := `#!/bin/sh
ssh="$SSH_CONNECTION$SSH_CLIENT$SSH_TTY"
echo "$* captured=$ARKISM_CAPTURE_CHILD${ssh:+ ssh}" >> "` + dir + `/starts"
if [ "$1" = --version ]; then echo "` + version + `"; exit 0; fi
if [ -e "` + dir + `/slow" ]; then exec sleep 30; fi
if [ -z "$ssh" ] && [ -e "` + dir + `/in" ]; then echo "Signed in"; exit 0; fi
if [ -n "$ssh" ] && [ -e "` + dir + `/in-ssh" ]; then echo "Signed in"; exit 0; fi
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
	if got := starts(); got != "--version captured=1\nlogin --status captured=1\nlogin --status captured=1 ssh\n" {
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
	if !AgySignedIn(exe, Home) || starts() != "login --status captured=1\n" {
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
	// Signing in leaves no trace in a key store either: the refresh button asks at once.
	starts()
	put(t, in, "", 0o600)
	AskAgySignInAgain()
	if !AgySignedIn(exe, Home) || starts() != "login --status captured=1\n" {
		t.Fatal("the refresh button did not ask")
	}
	// The time went backwards (a clock set back): the kept answer is not trusted for hours.
	if err := os.Remove(in); err != nil {
		t.Fatal(err)
	}
	age(t, -time.Hour)
	if AgySignedIn(exe, Home) {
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
	if AskAgySignInAgain(); !AgySignedIn(exe, Home) {
		t.Fatal("the refresh button turned a slow program into a sign-out")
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

// A sign-in made in an SSH session is found only in one: a service says it is one, and only then.
func TestAgySignInOfAnSSHSession(t *testing.T) {
	exe, starts := agyStandIn(t, "1.6.4")
	inSSH := func() bool { return AgyEnv(map[string]string{"SSH_TTY": "/dev/pts/1"})["SSH_CONNECTION"] != "" }
	put(t, filepath.Join(filepath.Dir(exe), "in-ssh"), "", 0o600)
	if !AgySignedIn(exe, Home) || !inSSH() {
		t.Fatal("the sign-in of an SSH session was not found")
	}
	starts()
	var out []byte
	if err := RunAgy(exe, Home, &out, "models"); err != nil || starts() != "models captured=1 ssh\n" {
		t.Fatal("a command must run the way the sign-in was found", err)
	}
	age(t, agySignedInFor) // that way is asked first from now on: one start
	if !AgySignedIn(exe, Home) || starts() != "login --status captured=1 ssh\n" {
		t.Fatal("asked the wrong way first")
	}
	// A sign-in made at the computer itself is found just the same, also by a program that a terminal session started.
	if err := os.Rename(filepath.Join(filepath.Dir(exe), "in-ssh"), filepath.Join(filepath.Dir(exe), "in")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSH_CONNECTION", "192.0.2.1 50000 192.0.2.2 22")
	age(t, agySignedInFor)
	if !AgySignedIn(exe, Home) || inSSH() || starts() != "login --status captured=1 ssh\nlogin --status captured=1\n" {
		t.Fatal("the sign-in at the computer was not found")
	}
	if env := AgyEnv(map[string]string{"SSH_CLIENT": "x", "HOME": "/h"}); len(env) != 1 {
		t.Fatal("this session is not the sign-in's", env)
	}
}

func TestAgyRefusedHere(t *testing.T) {
	agyStandIn(t, "1.6.4")
	// The answer of the real program (December 2026), word for word.
	const said = "FAILED_PRECONDITION (code 400): User location is not supported for the API use."
	if !IsGeminiRefused(said) || IsGeminiRefused("FAILED_PRECONDITION (code 400): Billing is off") {
		t.Fatal("the refusal is known by its words")
	}
	get := func(string, time.Duration) (map[string]any, error) {
		return map[string]any{"providers": map[string]any{"roles": map[string]any{"extract": map[string]any{"model": "antigravity-gemini-x", "via": "subscription"},
			"reflect": map[string]any{"model": "sonnet 5.5", "via": "subscription"}}}}, nil
	}
	pick := func(role string) string {
		model, via := RoleModel(get, map[string]any{"workspace_id": "w"}, role, "haiku")
		return model + "|" + via
	}
	if refused, today := AgyRefused(); refused || today || pick("extract") != "antigravity-gemini-x|subscription" {
		t.Fatal("nothing refused it", pick("extract"))
	}
	NoteAgyRefused(true)
	if refused, today := AgyRefused(); !refused || !today || pick("extract") != "haiku|" || pick("reflect") != "claude-sonnet-5-5|subscription" {
		t.Fatal("the model that ran before goes on, and only for Antigravity's", pick("extract"), pick("reflect"))
	}
	yesterday := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(agyRefusedFile(), yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	if refused, today := AgyRefused(); !refused || today || pick("extract") != "antigravity-gemini-x|subscription" {
		t.Fatal("one run a day asks again, and until then a person is still told")
	}
	NoteAgyRefused(false)
	if refused, _ := AgyRefused(); refused {
		t.Fatal("a run got through")
	}
}

// Both programs live in ~/.gemini: each counts as here by its own files only.
func TestWhoseGeminiFolderItIs(t *testing.T) {
	for _, c := range []struct {
		files       string
		gemini, agy bool
	}{
		{"", false, false},
		{"GEMINI.md", true, false}, // as before: nobody else is known to use the folder
		{"settings.json tmp/x", true, false},
		{"antigravity-cli/installation_id config/mcp_config.json GEMINI.md skills/a/SKILL.md", false, true},
		{"antigravity/x .DS_Store", false, true},
		{"antigravity-cli/x oauth_creds.json", true, true},
	} {
		home := t.TempDir()
		for _, f := range strings.Fields(c.files) {
			put(t, filepath.Join(home, ".gemini", f), "x", 0o600)
		}
		if gemini, agy := GeminiCLIHere(home), AntigravityHere(home); gemini != c.gemini || agy != c.agy {
			t.Errorf("%q: Gemini CLI %v, Antigravity %v", c.files, gemini, agy)
		}
	}
}
