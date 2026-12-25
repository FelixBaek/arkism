package crewrun

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/notifycfg"
)

type notifyEffectTransport func(*http.Request) (*http.Response, error)

func (f notifyEffectTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFlowEffectPreparedTelegramBytesStayFrozen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notify.json")
	if e := os.WriteFile(file, []byte(`{"telegram":{"ops":{"bot_token":"12345:synthetic","chat_id":"-123"}}}`), 0600); e != nil {
		t.Fatal(e)
	}
	e := &Engine{NotifyFile: file}
	p, err := e.prepareFlowNotify(map[string]string{"channel": "telegram", "to": "ops", "message": "exact {{input}}"}, "message")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.request.Preview, "synthetic") || !strings.Contains(p.request.Preview, "-123") {
		t.Fatal(p.request.Preview)
	}
	// Configuration changing after claim cannot mutate the already approved request.
	if err = os.WriteFile(file, []byte(`{"telegram":{"ops":{"bot_token":"67890:changed","chat_id":"-456"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	sent := 0
	e.HTTP = &http.Client{Transport: notifyEffectTransport(func(r *http.Request) (*http.Response, error) {
		sent++
		b, _ := io.ReadAll(r.Body)
		if r.URL.String() != "https://api.telegram.org/bot12345:synthetic/sendMessage" || string(b) != `{"chat_id":"-123","text":"exact message"}` {
			t.Fatal("prepared request changed", r.URL, string(b))
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":42}}`)), Header: http.Header{}}, nil
	})}
	if r := e.sendFlowNotify(context.Background(), p); r.Status != "succeeded" || sent != 1 {
		t.Fatal(r, sent)
	}
}

// What the settings save as a Slack address, an approved notice can be sent to.
func TestFlowEffectTakesTheSlackAddressesOfTheSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notify.json")
	for u, answer := range map[string]string{
		"https://hooks.slack.com/services/T000/B000/abcdefghijklmnopqrst":    "ok",
		"https://hooks.slack.com/workflows/T000/A000/100200300/abcdefghijkl": `{"ok":true}`,
	} {
		if err := notifycfg.Save(file, "", "slack", "ops", map[string]string{"webhook_url": u}); err != nil {
			t.Fatal(u, err)
		}
		e := &Engine{NotifyFile: file, HTTP: &http.Client{Transport: notifyEffectTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != u {
				t.Error("sent elsewhere", r.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(answer)), Header: http.Header{}}, nil
		})}}
		p, err := e.prepareFlowNotify(map[string]string{"channel": "slack", "to": "ops"}, "message")
		if err != nil {
			t.Fatal(u, err)
		}
		if r := e.sendFlowNotify(context.Background(), p); r.Status != "succeeded" {
			t.Fatal(u, r)
		}
	}
}

func TestFlowEffectRefusesArbitraryTargetsAndOversizePreview(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notify.json")
	e := &Engine{NotifyFile: file}
	slack := func(u string) {
		if err := os.WriteFile(file, []byte(`{"slack":{"ops":{"webhook_url":"`+u+`"}}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []string{"http://hooks.slack.com/services/T000/B000/abcdefghijklmnopqrst", "https://example.com/services/T000/B000/abcdefghijklmnopqrst", "https://hooks.slack.com/services/T000/B000/abcdefghijklmnopqrst?next=x"} {
		slack(u)
		if _, err := e.prepareFlowNotify(map[string]string{"channel": "slack", "to": "ops"}, "synthetic"); err == nil {
			t.Fatal("arbitrary endpoint accepted", u)
		}
	}
	slack("https://hooks.slack.com/services/T000/B000/abcdefghijklmnopqrst")
	for _, c := range []map[string]string{{"channel": "slack", "to": "ops", "message": strings.Repeat("한", 1501)}, {"channel": "slack", "to": "{{input}}"}, {"channel": "email", "to": "ops"}} {
		if _, err := e.prepareFlowNotify(c, "synthetic"); err == nil {
			t.Fatal("unsupported effect accepted", c)
		}
	}
}

func TestFlowEffectNoRedirectNoRetryAndPositiveAcknowledgementRequired(t *testing.T) {
	for _, tc := range []struct {
		channel string
		status  int
		body    string
	}{{"slack", 302, ""}, {"slack", 500, "error"}, {"slack", 200, "not ok"}, {"slack", 200, `{"ok":false}`}, {"telegram", 200, `{"ok":false}`}, {"telegram", 200, `{"ok":true}`}} {
		t.Run(tc.channel+tc.body, func(t *testing.T) {
			calls := 0
			e := &Engine{HTTP: &http.Client{Transport: notifyEffectTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": []string{"https://elsewhere.test"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}}
			p := preparedFlowNotify{channel: tc.channel, url: "https://hooks.slack.com/services/a/b/c", body: []byte(`{"text":"test"}`)}
			if r := e.sendFlowNotify(context.Background(), p); r.Status != "unknown" || calls != 1 {
				t.Fatal(r, calls)
			}
		})
	}
}

func TestFlowEffectImplicitProgressDoesNotSend(t *testing.T) {
	x := &runExec{flow: &flowExecution{}, item: CrewItem{Crew: Crew{Notify: &CrewNotify{Channels: []NotifyChannel{{Kind: "slack"}}}}}}
	x.progress("approval", "bounded approval preview")
	if len(x.events) != 0 {
		t.Fatal("FLOW queued an implicit external effect")
	}
}
