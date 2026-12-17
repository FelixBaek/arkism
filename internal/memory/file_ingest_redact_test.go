//go:build linux || windows

package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// contentRecorder keeps every policy request so a test can check what content reached policy.
type contentRecorder struct {
	Authorizer
	contents []string
}

func (p *contentRecorder) Authorize(ctx context.Context, token string, in Authorization) (Decision, error) {
	p.contents = append(p.contents, in.Content)
	return p.Authorizer.Authorize(ctx, token, in)
}

func TestFileIngestRedactsFileBodyOnlyWhenAsked(t *testing.T) {
	const secret = "ghp_abcdefghijklmnopqrstuvwxyz123456"
	for _, tc := range []struct {
		name, onSecret, mime, body string
		want                       error
	}{
		{"redact text", "redact", "text/plain", "deploy token " + secret + " expires", nil},
		{"redact json", "redact", "application/json", `{"note": "use ` + secret + ` <now>", "n": 1.50}`, nil},
		// A mask right after a secret label in JSON ("token": "[REDACTED:...]") still reads as a labeled secret.
		{"labeled json refuses", "redact", "application/json", `{"token":"` + secret + `"}`, ErrSecretDetected},
		{"default refuses", "", "text/plain", "deploy token " + secret, ErrSecretDetected},
		{"block refuses", "block", "text/plain", "deploy token " + secret, ErrSecretDetected},
	} {
		t.Run(tc.name, func(t *testing.T) { checkFileIngestRedaction(t, secret, tc.onSecret, tc.mime, tc.body, tc.want) })
	}
}

func checkFileIngestRedaction(t *testing.T, secret, onSecret, mime, body string, want error) {
	t.Helper()
	f := newFixture(t)
	f.svc.BlobDirectory = blobTestDir(t)
	policy := &contentRecorder{Authorizer: f.auth}
	f.svc.Auth = policy
	in := FileIngestInput{Source: sourceInput(CreateInput{Scope: scopeA, OnSecret: onSecret}), Artifact: FileArtifactSpec{Kind: "tool_output", MIME: mime, Digest: ContentHash(body)}}
	out, err := f.svc.IngestFile(testCtx, f.human, in, []byte(body))
	if !errors.Is(err, want) {
		t.Fatalf("err %v want %v", err, want)
	}
	for _, content := range policy.contents {
		if strings.Contains(content, secret) {
			t.Fatal("secret sent to policy")
		}
	}
	if want != nil {
		return
	}
	if !out.Source.Inspection.Redacted || out.Artifact.Digest == ContentHash(body) {
		t.Fatalf("file body not masked: %+v", out.Artifact)
	}
	content, err := f.svc.ReadArtifact(testCtx, f.human, scopeA, out.Source.ID, out.Artifact.ID)
	if err != nil || strings.Contains(string(content), secret) || !strings.Contains(string(content), "[REDACTED:GITHUB_TOKEN:") || ContentHash(string(content)) != out.Artifact.Digest {
		t.Fatalf("stored body %q: %v", content, err)
	}
}

func TestRedactJSONStringsKeepsNumbersAndMarkup(t *testing.T) {
	scrub := func(x string) (string, bool) { return strings.ReplaceAll(x, "s3cr3t", "[M]"), true }
	got, ok := redactJSONStrings(`{"b": "<s3cr3t>", "a": [1.50, "s3cr3t", null]}`, scrub)
	if !ok || got != `{"a":[1.50,"[M]",null],"b":"<[M]>"}` {
		t.Fatalf("%v %s", ok, got)
	}
	if got, ok := redactJSONStrings(`{"a": "plain"}`, scrub); !ok || got != `{"a": "plain"}` {
		t.Fatalf("unchanged body rewritten: %s", got)
	}
	if _, ok := redactJSONStrings(`{"a":`, scrub); ok {
		t.Fatal("broken JSON accepted")
	}
}
