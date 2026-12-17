package memory

import (
	"errors"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// A write that masks a secret leaves one inspection:redacted:<KIND> audit event per kind, without the
// value, and the stats endpoint counts them per day and per kind.
func TestSecretRedactionsAreAuditedAndCounted(t *testing.T) {
	f := newOpsFixture(t)
	tok := randomToken(rand.New(rand.NewPCG(31, 32)), "", b62Alphabet, 40)
	r, err := f.svc.Create(testCtx, f.human, "sources", sourceInput(CreateInput{Scope: scopeA, Text: "deploy key " + tok + " and " + tok, OnSecret: "redact"}))
	if err != nil || !r.Inspection.Redacted {
		t.Fatal(r, err)
	}
	if _, err := f.svc.Create(testCtx, f.human, "sources", sourceInput(CreateInput{Scope: scopeA, Text: "nothing secret here"})); err != nil {
		t.Fatal(err)
	}
	events := slices.DeleteFunc(f.repo.rows("audit_events"), func(e Record) bool { return !strings.HasPrefix(e.Kind, secretRedactionAction) })
	if len(events) != 1 || events[0].Kind != secretRedactionAction+"HIGH_ENTROPY" || events[0].Target == nil || events[0].Target.ID != r.ID {
		t.Fatalf("redaction events = %+v", events)
	}
	if strings.Contains(structuredText(events[0]), tok) {
		t.Fatal("the audit event holds the secret")
	}
	now := time.Now().UTC()
	stats, err := f.svc.SecretRedactionStats(testCtx, f.human, scopeA, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || stats.Total != 1 || len(stats.ByKind) != 1 || stats.ByKind[0].Key != "HIGH_ENTROPY" || stats.ByKind[0].Count != 1 ||
		len(stats.ByDay) != 1 || stats.ByDay[0].Bucket != now.Format("2006-01-02") || stats.Authority != AuthorityDataOnly {
		t.Fatalf("stats = %+v, %v", stats, err)
	}
	if !slices.ContainsFunc(stats.Process, func(c OpsCount) bool { return c.Key == "HIGH_ENTROPY" && c.Count >= 2 }) {
		t.Fatalf("process counts = %+v", stats.Process)
	}
	other, err := f.svc.SecretRedactionStats(testCtx, f.human, scopeB, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || other.Total != 0 || len(other.ByKind) != 0 {
		t.Fatalf("another space = %+v, %v", other, err)
	}
	if _, err := f.svc.SecretRedactionStats(testCtx, f.agent, scopeA, now.Add(-time.Hour), now); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent read the redaction stats", err)
	}
}

func TestSecretRedactionStatsRoute(t *testing.T) {
	f := newOpsFixture(t)
	mux := http.NewServeMux()
	secretRedactionRoutes(mux, f.svc)
	for path, want := range map[string]int{
		"/v1/secret-redactions/stats?workspace_id=" + scopeA.WorkspaceID + "&project_id=" + scopeA.ProjectID:                      http.StatusOK,
		"/v1/secret-redactions/stats?workspace_id=" + scopeA.WorkspaceID + "&project_id=" + scopeA.ProjectID + "&from=not-a-time": http.StatusBadRequest,
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+f.human)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != want || want == http.StatusOK && !strings.Contains(rec.Body.String(), `"by_kind"`) {
			t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
}
