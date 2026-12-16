package memory

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// HandoffRows is the fake's handoff page: the newest packets of one scope.
func (f *fakeRepo) HandoffRows(_ context.Context, scope Scope, limit int) ([]Record, error) {
	if checkScope(scope) != nil || limit < 1 || limit > handoffScanLimit {
		return nil, ErrInvalid
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Record
	for _, r := range f.rowsLocked(colWorkCheckpoints) {
		if sameScope(r.Scope, scope) && r.Status == statusActive && strings.HasPrefix(r.ID, handoffIDPrefix) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func handoffInput(event string) HandoffCreateInput {
	return HandoffCreateInput{Scope: scopeA, EventID: event, Summary: "리스 테이블을 붙이고 테스트를 남김",
		Decisions: []string{"전용 테이블 사용"}, OpenIssues: []string{"화면 목록 미정"}, ActiveFiles: []string{"internal/memory/task_leases.go"},
		LinkedSkillIDs: []string{"skill-go-tests"}}
}

// expireHandoff moves a stored packet's expiry into the past.
func expireHandoff(t *testing.T, f *fixture, id string) {
	t.Helper()
	err := f.svc.Repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		r, err := tx.Get(ctx, colWorkCheckpoints, scopeA, id)
		if err != nil {
			return err
		}
		pkg := *r.WorkCheckpoint.Package
		h := *pkg.Handoff
		h.ExpiresAt = time.Now().Add(-time.Minute).UTC().Truncate(time.Millisecond)
		pkg.Handoff = &h
		next := r
		next.Revision++
		next.WorkCheckpoint = &WorkCheckpoint{Package: &pkg}
		return tx.Replace(ctx, colWorkCheckpoints, next, r.Revision)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHandoffCreateClaimAndSecondClaimRefused(t *testing.T) {
	f := newFixture(t)
	before := time.Now()
	created, err := f.svc.CreateHandoff(testCtx, f.agent, handoffInput("h-1"))
	if err != nil {
		t.Fatal(err)
	}
	if !isHandoffID(created.HandoffID) || created.Revision != 1 || created.State != HandoffStateOpen || created.Authority != AuthorityDataOnly ||
		created.ExpiresAt.Before(before.Add(24*time.Hour-time.Second)) || created.ExpiresAt.After(time.Now().Add(24*time.Hour)) {
		t.Fatalf("created = %+v", created)
	}
	// The retried event answers the same packet; a changed request is a conflict.
	if again, err := f.svc.CreateHandoff(testCtx, f.agent, handoffInput("h-1")); err != nil || again.HandoffID != created.HandoffID {
		t.Fatalf("replay = %+v %v", again, err)
	}
	changed := handoffInput("h-1")
	changed.Summary = "다른 요약"
	if _, err := f.svc.CreateHandoff(testCtx, f.agent, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed replay = %v", err)
	}
	// resume_work and list_work see it as open work.
	view, err := f.svc.GetWorkCheckpoint(testCtx, f.human, WorkCheckpointGetInput{Scope: scopeA, ID: created.HandoffID})
	if err != nil || view.Package.Handoff == nil || view.Package.Handoff.State != HandoffStateOpen || view.Package.Goal != handoffInput("").Summary {
		t.Fatalf("view = %+v %v", view, err)
	}
	list, err := f.svc.ListWorkCheckpoints(testCtx, f.human, WorkCheckpointListInput{Scope: scopeA})
	if err != nil || len(list.Items) != 1 || list.Items[0].HandoffState != HandoffStateOpen {
		t.Fatalf("list = %+v %v", list, err)
	}

	// The newest open packet is claimed when no id is given.
	claimed, err := f.svc.ClaimHandoff(testCtx, f.human, HandoffClaimInput{Scope: scopeA, SessionID: "codex-1"})
	if err != nil || claimed.HandoffID != created.HandoffID || claimed.State != HandoffStateClaimed || claimed.Revision != 2 ||
		claimed.Package.Handoff.ClaimedBy != taskLeaseHolder("human-1", "", "codex-1") || claimed.Package.Handoff.ClaimedAt == nil ||
		len(claimed.Package.Handoff.OpenIssues) != 1 || len(claimed.Package.Handoff.LinkedSkillIDs) != 1 {
		t.Fatalf("claimed = %+v %v", claimed, err)
	}
	if _, err := f.svc.ClaimHandoff(testCtx, f.agent, HandoffClaimInput{Scope: scopeA, HandoffID: created.HandoffID}); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "already claimed") {
		t.Fatalf("second claim = %v", err)
	}
	if _, err := f.svc.ClaimHandoff(testCtx, f.agent, HandoffClaimInput{Scope: scopeA}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nothing open = %v", err)
	}
	// save_work may neither write a handoff block nor overwrite a packet.
	pkg := workCheckpointPackage()
	if _, err := workCheckpointSave(f, f.agent, created.HandoffID, "s-1", 2, pkg); !errors.Is(err, ErrConflict) {
		t.Fatalf("save over handoff = %v", err)
	}
	pkg.Handoff = &WorkCheckpointHandoff{State: HandoffStateOpen, ExpiresAt: time.Now().Add(time.Hour)}
	if _, err := workCheckpointSave(f, f.agent, "plain-work", "s-1", 0, pkg); !errors.Is(err, ErrInvalid) {
		t.Fatalf("save with handoff = %v", err)
	}
}

func TestHandoffConcurrentClaimHasOneWinner(t *testing.T) {
	f := newFixture(t)
	created, err := f.svc.CreateHandoff(testCtx, f.agent, handoffInput("race"))
	if err != nil {
		t.Fatal(err)
	}
	const n = 16
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = f.svc.ClaimHandoff(testCtx, f.agent, HandoffClaimInput{Scope: scopeA, HandoffID: created.HandoffID})
		}()
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, ErrConflict):
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatalf("wins = %d", wins)
	}
}

func TestHandoffExpiredIsNotClaimable(t *testing.T) {
	f := newFixture(t)
	created, err := f.svc.CreateHandoff(testCtx, f.agent, handoffInput("old"))
	if err != nil {
		t.Fatal(err)
	}
	expireHandoff(t, f, created.HandoffID)
	if _, err := f.svc.ClaimHandoff(testCtx, f.human, HandoffClaimInput{Scope: scopeA, HandoffID: created.HandoffID}); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("claim expired = %v", err)
	}
	if _, err := f.svc.ClaimHandoff(testCtx, f.human, HandoffClaimInput{Scope: scopeA}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("newest open = %v", err)
	}
	view, err := f.svc.GetWorkCheckpoint(testCtx, f.human, WorkCheckpointGetInput{Scope: scopeA, ID: created.HandoffID})
	if err != nil || view.Package.Handoff.State != HandoffStateExpired {
		t.Fatalf("view = %+v %v", view, err)
	}
	list, err := f.svc.ListWorkCheckpoints(testCtx, f.human, WorkCheckpointListInput{Scope: scopeA})
	if err != nil || len(list.Items) != 1 || list.Items[0].HandoffState != HandoffStateExpired {
		t.Fatalf("list = %+v %v", list, err)
	}
	// A newer open packet is still found past the expired one.
	fresh, err := f.svc.CreateHandoff(testCtx, f.agent, handoffInput("new"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.ClaimHandoff(testCtx, f.human, HandoffClaimInput{Scope: scopeA}); err != nil || got.HandoffID != fresh.HandoffID {
		t.Fatalf("claim fresh = %+v %v", got, err)
	}
}

func TestHandoffAddressedToAnotherAgent(t *testing.T) {
	f := newFixture(t)
	in := handoffInput("to-codex")
	in.ToAgent = "codex"
	created, err := f.svc.CreateHandoff(testCtx, f.agent, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ClaimHandoff(testCtx, f.human, HandoffClaimInput{Scope: scopeA, Agent: "cursor"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other agent newest = %v", err)
	}
	if _, err := f.svc.ClaimHandoff(testCtx, f.human, HandoffClaimInput{Scope: scopeA, Agent: "cursor", HandoffID: created.HandoffID}); !errors.Is(err, ErrDenied) {
		t.Fatalf("other agent by id = %v", err)
	}
	if got, err := f.svc.ClaimHandoff(testCtx, f.human, HandoffClaimInput{Scope: scopeA, Agent: "codex"}); err != nil || got.HandoffID != created.HandoffID {
		t.Fatalf("codex = %+v %v", got, err)
	}
}

func TestHandoffInputChecksAndSecrets(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]struct {
		edit func(*HandoffCreateInput)
		want error
	}{
		"secret summary":   {func(in *HandoffCreateInput) { in.Summary = "password: hunter2secret" }, ErrSecretDetected},
		"secret issue":     {func(in *HandoffCreateInput) { in.OpenIssues = []string{"-----BEGIN RSA PRIVATE KEY----- abc"} }, ErrSecretDetected},
		"secret file":      {func(in *HandoffCreateInput) { in.ActiveFiles = []string{"password: hunter2secret"} }, ErrSecretDetected},
		"empty summary":    {func(in *HandoffCreateInput) { in.Summary = "" }, ErrInvalid},
		"ttl too long":     {func(in *HandoffCreateInput) { in.TTLMinutes = handoffMaxTTLMinutes + 1 }, ErrInvalid},
		"negative ttl":     {func(in *HandoffCreateInput) { in.TTLMinutes = -1 }, ErrInvalid},
		"bad event":        {func(in *HandoffCreateInput) { in.EventID = "a b" }, ErrInvalid},
		"too many files":   {func(in *HandoffCreateInput) { in.ActiveFiles = make([]string, handoffMaxLinks+1) }, ErrInvalid},
		"bad to_agent":     {func(in *HandoffCreateInput) { in.ToAgent = " codex" }, ErrInvalid},
		"long skill links": {func(in *HandoffCreateInput) { in.LinkedSkillIDs = []string{strings.Repeat("s", 257)} }, ErrInvalid},
	} {
		in := handoffInput("checks")
		c.edit(&in)
		if _, err := f.svc.CreateHandoff(testCtx, f.agent, in); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if _, err := f.svc.CreateHandoff(testCtx, f.work, handoffInput("worker")); !errors.Is(err, ErrDenied) {
		t.Fatalf("read-only role = %v", err)
	}
	in := handoffInput("week")
	in.TTLMinutes = handoffMaxTTLMinutes
	if out, err := f.svc.CreateHandoff(testCtx, f.agent, in); err != nil || out.ExpiresAt.Before(time.Now().Add(7*24*time.Hour-time.Minute)) {
		t.Fatalf("seven days = %+v %v", out, err)
	}
	if len(f.repo.rows(colWorkCheckpoints)) != 1 {
		t.Fatalf("refused inputs stored rows: %d", len(f.repo.rows(colWorkCheckpoints)))
	}
	if _, err := f.svc.ClaimHandoff(testCtx, f.agent, HandoffClaimInput{Scope: scopeA, HandoffID: "plain-work"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-handoff id = %v", err)
	}
}

// A plain checkpoint reads back exactly as before: no handoff key anywhere.
func TestPlainWorkCheckpointOutputHasNoHandoffFields(t *testing.T) {
	f := newFixture(t)
	if _, err := workCheckpointSave(f, f.agent, "plain-work", "e-1", 0, workCheckpointPackage()); err != nil {
		t.Fatal(err)
	}
	view, err := f.svc.GetWorkCheckpoint(testCtx, f.human, WorkCheckpointGetInput{Scope: scopeA, ID: "plain-work"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.ListWorkCheckpoints(testCtx, f.human, WorkCheckpointListInput{Scope: scopeA})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{view, list} {
		raw, _ := json.Marshal(v)
		if strings.Contains(string(raw), "handoff") {
			t.Fatalf("plain output mentions handoff: %s", raw)
		}
	}
}
