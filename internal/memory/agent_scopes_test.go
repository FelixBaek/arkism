package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// AgentScopes is the fake's list of agents with active rows of a collection.
func (f *fakeRepo) AgentScopes(_ context.Context, scope Scope, collection string) ([]Scope, error) {
	var out []Scope
	for _, r := range f.rows(collection) {
		if at := (Scope{scope.WorkspaceID, scope.ProjectID, scope.UserID, r.Scope.AgentID}); r.Scope == at && r.Status == statusActive {
			out = append(out, at)
		}
	}
	return out, nil
}

// Agents of one user that work under names of their own can still write to each other and hand work over.
// Another user's session, even one with the same id, sees nothing of it.
func checkAgentsReachEachOther(t *testing.T, f *fixture) {
	named := func(user, agent string) Scope {
		return Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, UserID: user, AgentID: agent}
	}
	send := func(from Scope, text string) {
		t.Helper()
		time.Sleep(2 * time.Millisecond) // the store keeps milliseconds
		if _, err := f.svc.SendSessionMessage(testCtx, f.agent, SessionMessageSendInput{Scope: from, EventID: ContentHash(text), TargetSession: "sess-b", FromSession: "sess-a", Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	take := func(as Scope, limit int, want ...string) {
		t.Helper()
		got, err := f.svc.TakeSessionMessages(testCtx, f.agent, SessionMessageTakeInput{Scope: as, Session: "sess-b", Limit: limit})
		if err != nil || len(got.Items) != len(want) {
			t.Fatalf("%+v took %+v, %v; want %q", as, got, err, want)
		}
		for i, item := range got.Items {
			if item.Text != want[i] {
				t.Fatalf("item %d = %q, want %q", i, item.Text, want[i])
			}
		}
	}
	send(named("user-1", "a"), "from a")
	send(named("user-1", ""), "from no name")
	send(named("user-1", "b"), "from b")
	take(named("user-2", "b"), 0)
	take(named("user-1", "b"), 2, "from a", "from no name")
	take(named("user-1", ""), 2, "from b")
	take(named("user-1", "b"), 0)

	packet := func(from Scope, event, to string) string {
		t.Helper()
		in := handoffInput(event)
		in.Scope, in.ToAgent = from, to
		out, err := f.svc.CreateHandoff(testCtx, f.agent, in)
		if err != nil {
			t.Fatal(err)
		}
		return out.HandoffID
	}
	claim := func(as Scope, id string) (HandoffClaimOutput, error) {
		return f.svc.ClaimHandoff(testCtx, f.agent, HandoffClaimInput{Scope: as, HandoffID: id, SessionID: "sess-b"})
	}
	forB, forC := packet(named("user-1", "a"), "h-1", "b"), packet(named("user-1", "a"), "h-2", "c")
	if _, err := claim(named("user-2", "b"), forB); !errors.Is(err, ErrNotFound) {
		t.Fatal("another user claimed it", err)
	}
	got, err := claim(named("user-1", "b"), "")
	if err != nil || got.HandoffID != forB || got.Package.Handoff.FromAgent != "a" || got.Package.Handoff.ClaimedBy != taskLeaseHolder("agent-1", "b", "sess-b") {
		t.Fatalf("b claimed %+v, %v", got, err)
	}
	// Who claimed it can read it again, under any session; nobody else, and not a packet not claimed yet.
	read := func(token string, as Scope, id string) (WorkCheckpointView, error) {
		return f.svc.GetWorkCheckpoint(testCtx, token, WorkCheckpointGetInput{Scope: as, ID: id})
	}
	if view, err := read(f.agent, named("user-1", "b"), forB); err != nil || view.Package.Goal != got.Package.Goal || view.Package.Handoff.State != HandoffStateClaimed {
		t.Fatalf("b lost the packet it claimed: %+v, %v", view, err)
	}
	if _, err := claim(named("user-1", "b"), forB); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "resume_work") {
		t.Fatal(err)
	}
	for name, try := range map[string]struct {
		token string
		as    Scope
		id    string
	}{"another user": {f.agent, named("user-2", "b"), forB}, "another principal": {f.human, named("user-1", "b"), forB}, "a packet nobody claimed": {f.agent, named("user-1", "b"), forC}} {
		if _, err := read(try.token, try.as, try.id); !errors.Is(err, ErrNotFound) {
			t.Fatal(name, err)
		}
	}
	if _, err := claim(named("user-1", "b"), ""); !errors.Is(err, ErrNotFound) {
		t.Fatal("b took a packet for c", err)
	}
	if _, err := claim(named("user-1", "b"), forC); !errors.Is(err, ErrDenied) {
		t.Fatal("b took a packet for c by its id", err)
	}
	if got, err := claim(named("user-1", "c"), forC); err != nil || got.HandoffID != forC {
		t.Fatal(got, err)
	}
}

func TestAgentsWithTheirOwnNamesReachEachOther(t *testing.T) {
	checkAgentsReachEachOther(t, sessionMessageFixture(t))
}

func TestPostgresAgentsWithTheirOwnNamesReachEachOther(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	checkAgentsReachEachOther(t, f)

	// A work ID exists once in the store: the name that comes second is told so, whatever revision it sends.
	save := func(agent, event string, revision int64) error {
		scope := scopeA
		scope.AgentID = agent
		_, err := f.svc.SaveWorkCheckpoint(testCtx, f.agent, WorkCheckpointSaveInput{Scope: scope, ID: "work-1", EventID: event, ExpectedRevision: revision, Package: workCheckpointPackage()})
		return err
	}
	if err := save("a", "first", 0); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		agent, event string
		revision     int64
		want         string
	}{{"b", "taken", 0, "save this under a new id"}, {"b", "none", 1, "expected_revision 0"}, {"a", "old", 0, "revision: sent 0, stored 1"}} {
		if err := save(c.agent, c.event, c.revision); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%+v: %v", c, err)
		}
	}
	if err := save("a", "second", 1); err != nil {
		t.Fatal(err)
	}
}
