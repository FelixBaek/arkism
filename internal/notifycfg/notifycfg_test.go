package notifycfg

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

const (
	tok  = "123456:AAH3abcdefghijklmnopqrstuvwxyz"
	hook = "https://hooks.slack.com/services/T000/B000/abcdefghijklmnopqrst"
)

func TestSaveListMaskRemoveKeepsOthers(t *testing.T) {
	p := filepath.Join(t.TempDir(), "notify.json")
	_ = os.WriteFile(p, []byte(`{"email":{"default":{"host":"smtp.x"}}}`), 0o600)
	if err := Save(p, "", "telegram", "", map[string]string{"bot_token": tok, "chat_id": "-100123"}); err != nil {
		t.Fatal(err)
	}
	if err := Save(p, "", "slack", "", map[string]string{"webhook_url": hook}); err != nil {
		t.Fatal(err)
	}
	l, _ := List(p, "")
	raw, _ := json.Marshal(l)
	if len(l) != 2 || l[1].Last4 != "wxyz" || l[1].ChatID != "-100123" || strings.Contains(string(raw), "AAH3") || strings.Contains(string(raw), "hooks.slack") {
		t.Fatalf("list leaked or wrong: %s", raw)
	}
	// Changing only the chat keeps the stored token.
	if err := Save(p, "", "telegram", "", map[string]string{"chat_id": "@felixchat"}); err != nil {
		t.Fatal(err)
	}
	if err := Remove(p, "", "slack", "default"); err != nil {
		t.Fatal(err)
	}
	disk, _ := os.ReadFile(p)
	if !strings.Contains(string(disk), "smtp.x") || !strings.Contains(string(disk), tok) || strings.Contains(string(disk), "hooks.slack") {
		t.Fatalf("file after edits: %s", disk)
	}
	if st, _ := os.Stat(p); st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestSaveRejectsBadInput(t *testing.T) {
	p := filepath.Join(t.TempDir(), "notify.json")
	for _, c := range []struct {
		ch string
		f  map[string]string
	}{
		{"telegram", map[string]string{"bot_token": "nope", "chat_id": "-100123"}},
		{"telegram", map[string]string{"bot_token": tok, "chat_id": "x y"}},
		{"telegram", map[string]string{"chat_id": "-100123"}}, // no stored token
		{"slack", map[string]string{"webhook_url": "http://evil.example/hook"}},
		{"email", nil},
	} {
		if err := Save(p, "", c.ch, "", c.f); err != ErrInvalid {
			t.Errorf("%s %v: %v", c.ch, c.f, err)
		}
	}
	if Save(p, "", "slack", "Bad Name", map[string]string{"webhook_url": hook}) != ErrInvalid {
		t.Error("name accepted")
	}
}

// The settings and the runs ask the same question about a Slack address.
func TestSlackWebhookIsOneOfSlacksOwnAddresses(t *testing.T) {
	for _, u := range []string{hook, "https://hooks.slack.com/workflows/T000/A000/100200300/abcdefghijkl"} {
		if !SlackWebhook(u) {
			t.Error("refused", u)
		}
	}
	for _, u := range []string{
		"http" + strings.TrimPrefix(hook, "https"),
		strings.Replace(hook, "hooks.slack.com", "example.com", 1),
		strings.Replace(hook, "hooks.slack.com", "hooks.slack.com:443", 1),
		strings.Replace(hook, "hooks.slack.com", "hooks.slack.com@example.com", 1),
		strings.Replace(hook, "/services/", "/other/", 1),
		strings.Replace(hook, "T000/B000", "T000%2fB000", 1),
		hook + "?next=x", hook + "#x", hook + "/more", hook + "\n",
		"https://hooks.slack.com/services/T000/B000/abc", // cut off while copying
		"https://hooks.slack.com/services/T0000000000/B00000000000",
		"https://hooks.slack.com/workflows/" + strings.Repeat("/", 30),
	} {
		if SlackWebhook(u) {
			t.Error("accepted", u)
		}
	}
}

func TestTestSendsAndHidesSecrets(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.URL.Path + " " + string(b)
		if strings.Contains(r.URL.Path, "bad") {
			w.WriteHeader(401)
		}
	}))
	defer srv.Close()
	old := TelegramAPI
	TelegramAPI = srv.URL
	defer func() { TelegramAPI = old }()
	p := filepath.Join(t.TempDir(), "notify.json")
	_ = Save(p, "", "telegram", "", map[string]string{"bot_token": tok, "chat_id": "-100123"})
	if err := Test(context.Background(), p, "", "telegram", "default"); err != nil || !strings.Contains(got, "/bot"+tok+"/sendMessage") || !strings.Contains(got, "-100123") {
		t.Fatalf("err=%v got=%s", err, got)
	}
	_ = Save(p, "", "telegram", "bad", map[string]string{"bot_token": "123456:badbadbadbadbadbadbadbad", "chat_id": "-100123"})
	err := Test(context.Background(), p, "", "telegram", "bad")
	if err == nil || strings.Contains(err.Error(), "badbad") || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("err=%v", err)
	}
	if Test(context.Background(), p, "", "slack", "default") != ErrInvalid {
		t.Error("missing dest should be invalid")
	}
}

func TestScopeKeyNoCollision(t *testing.T) {
	if ScopeKey("a/b", "c") == ScopeKey("a", "b/c") {
		t.Fatal("scope keys collide")
	}
}

// The server and the desktop's runner start with different ARKISM_AGENTS_STATE; both must land on one file.
func TestPathIgnoresAgentsStateButKeepsAnOldFile(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	oldHome, oldState := host.Home, host.AgentsState
	t.Cleanup(func() { host.Home, host.AgentsState = oldHome, oldState })
	host.Home, host.AgentsState = home, state
	t.Setenv("ARKISM_CREW_NOTIFY", "")
	want := filepath.Join(home, ".config", "arkism", "notify.json")
	if got := Path(); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	old := filepath.Join(state, "notify.json")
	_ = os.WriteFile(old, []byte(`{}`), 0o600)
	if got := Path(); got != old {
		t.Fatalf("an existing old file must still be used, got %q", got)
	}
	_ = os.MkdirAll(filepath.Dir(want), 0o700)
	_ = os.WriteFile(want, []byte(`{}`), 0o600)
	if got := Path(); got != want {
		t.Fatalf("the new file wins once it exists, got %q", got)
	}
	t.Setenv("ARKISM_CREW_NOTIFY", "/x/notify.json")
	if got := Path(); got != "/x/notify.json" {
		t.Fatalf("explicit setting must win, got %q", got)
	}
}
