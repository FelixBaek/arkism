package memory

import (
	"slices"
	"testing"
)

// A project the worker has no grant in keeps its embedding jobs for good, and row security hides them from the
// worker: the health route and a search by meaning are the only ones that can say so. Rights of a real install.
func TestPostgresMissingWorkerGrantIsReported(t *testing.T) {
	e := newInstalledScopeEnv(t)
	worker := testPrincipalToken("missing worker")
	other := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "elsewhere"}
	e.grant(t, other, "worker", roleService, worker, "*")
	e.svc.Embedder = &fakeEmbedder{space: "test:meaning", dim: VectorDimension}
	access := func() string {
		t.Helper()
		var health ComponentHealth
		if code := e.call(t, e.owner, "GET", "/metrics/health?"+userScopeQuery(e.aliceS), nil, &health); code != 200 {
			t.Fatal(code)
		}
		return health.WorkerAccess
	}
	mem := e.remember(t, e.aliceAI, e.alice, e.aliceS, "The quokka feeder is refilled on Mondays")
	// The words of this question are in no memory, so only the meaning can find one.
	search := func(token string, modes ...string) (found bool, degraded []string) {
		t.Helper()
		var out ContextBundle
		if code := e.call(t, token, "POST", "/v1/search", SearchInput{Scope: e.aliceS, Query: "snack schedule", Modes: modes}, &out); code != 200 {
			t.Fatal(code)
		}
		return slices.ContainsFunc(out.Items, func(h Hit) bool { return h.ID == mem.ID }), out.Degraded
	}

	if got := access(); got != "disabled" {
		t.Fatal("no worker token on the API", got)
	}
	if _, degraded := search(e.alice); slices.Contains(degraded, degradedNoWorker) {
		t.Fatal("blamed a worker the API does not know", degraded)
	}
	e.svc.ReadinessToken = worker
	if got := access(); got != workerAccessMissing {
		t.Fatal("missing grant not reported", got)
	}
	for _, token := range []string{e.alice, e.aliceAI} {
		if found, degraded := search(token); found || !slices.Contains(degraded, degradedNoWorker) {
			t.Fatal("missing grant not reported by the search", found, degraded)
		}
	}
	if _, degraded := search(e.alice, "exact", "fts"); len(degraded) != 0 {
		t.Fatal("a search by words needs no worker", degraded)
	}

	e.grant(t, e.project, "worker", roleService, worker, "*")
	if got := access(); got != "ready" {
		t.Fatal(got)
	}
	for range 40 {
		_ = e.svc.WorkOnce(ContextWithPostgresToken(testCtx, worker), worker)
	}
	if found, degraded := search(e.alice); !found || len(degraded) != 0 {
		t.Fatal("the memory is not found once the worker has its grant", found, degraded)
	}

	if err := e.admin.SetPrincipalActive(testCtx, "worker", false); err != nil {
		t.Fatal(err)
	}
	if got := access(); got != "unavailable" {
		t.Fatal("a worker that is no longer accepted", got)
	}
}
