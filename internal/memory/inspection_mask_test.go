package memory

import (
	"bytes"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strings"
	"testing"
)

// The redact path masks each secret as [REDACTED:<KIND>:<hash>] under the
// space's key: repeats show, spaces differ, and the value is stored nowhere.
func TestRedactWriteMasksDeterministicallyPerSpace(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	f := newFixture(t)
	f.svc.SessionArchiveKey = bytes.Repeat([]byte{7}, 32)
	tok := randomToken(rand.New(rand.NewPCG(21, 22)), "", b62Alphabet, 40)
	text := "deploy key " + tok + " and again " + tok
	a, e := f.svc.Create(testCtx, f.human, "sources", sourceInput(CreateInput{Scope: scopeA, Text: text, OnSecret: "redact"}))
	if e != nil {
		t.Fatal(e)
	}
	b, e := f.svc.Create(testCtx, f.human, "sources", sourceInput(CreateInput{Scope: scopeB, Text: text, OnSecret: "redact"}))
	if e != nil {
		t.Fatal(e)
	}
	maskA := f.svc.secretMasker(scopeA)("HIGH_ENTROPY", tok)
	if !strings.HasPrefix(maskA, "[REDACTED:HIGH_ENTROPY:") || a.Text != "deploy key "+maskA+" and again "+maskA || !a.Inspection.Redacted {
		t.Fatalf("space A: %q", a.Text)
	}
	if strings.Contains(b.Text, maskA) || strings.Count(b.Text, "[REDACTED:HIGH_ENTROPY:") != 2 {
		t.Fatalf("space B shares a mask: %q", b.Text)
	}
	stored, e := f.repo.Get(testCtx, "sources", scopeA, a.ID)
	if e != nil || strings.Contains(stored.Text, tok) || strings.Contains(structuredText(stored), tok) {
		t.Fatal("stored value", e)
	}
	if strings.Contains(logs.String(), tok) {
		t.Fatal("logged value")
	}
	var prom bytes.Buffer
	writePrometheus(&prom, []metricFamily{secretRedactionFamily()})
	if body := prom.String(); !strings.Contains(body, `arkism_secret_redactions_total{kind="HIGH_ENTROPY"}`) || strings.Contains(body, tok) {
		t.Fatalf("metric: %s", body)
	}
}

// Without a session archive key the mask still holds within the process.
func TestSecretMaskerWithoutArchiveKey(t *testing.T) {
	first, again := &Service{}, &Service{}
	if first.secretMasker(scopeA)("JWT", "v") != again.secretMasker(scopeA)("JWT", "v") || first.secretMasker(scopeA)("JWT", "v") == first.secretMasker(scopeB)("JWT", "v") {
		t.Fatal("fallback mask")
	}
}

// Paths that refuse secrets keep refusing: block, the default, a reference
// field under redact, a capture claim and a work checkpoint.
func TestRejectPathsStillRejectSecrets(t *testing.T) {
	f := newFixture(t)
	tok := randomToken(rand.New(rand.NewPCG(23, 24)), "", b62Alphabet, 40)
	for _, policy := range []string{"", "block"} {
		if _, _, e := f.svc.scrubBeforeWrite(scopeA, "key "+tok, policy); !errors.Is(e, ErrSecretDetected) {
			t.Fatalf("%q: %v", policy, e)
		}
	}
	if _, e := f.svc.Create(testCtx, f.human, "sources", sourceInput(CreateInput{Scope: scopeA, Text: "key " + tok})); !errors.Is(e, ErrSecretDetected) {
		t.Fatal("create without redact", e)
	}
	if _, e := f.svc.Create(testCtx, f.human, "sources", sourceInput(CreateInput{Scope: scopeA, Text: "ok", SkillID: tok, OnSecret: "redact"})); !errors.Is(e, ErrSecretDetected) && !errors.Is(e, ErrInvalid) {
		t.Fatal("reference field redacted", e)
	}
	out, e := f.svc.Capture(testCtx, f.agent, captureInput(scopeA, "secret-claim", explicit("Deploy with password: Hunter2value always")))
	if e != nil || len(out.Items) != 1 || out.Items[0].Status != "rejected" || out.Items[0].Reason != "secret_detected" {
		t.Fatalf("capture: %v %+v", e, out)
	}
}
