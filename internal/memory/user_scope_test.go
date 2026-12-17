package memory

import (
	"context"
	"testing"
)

func TestGrantActionKeepsUserIDsAndRefusesForgedBindings(t *testing.T) {
	for in, want := range map[string]string{" READ:Memories ": "read:memories", "*": "*", "as_user:Alice@Example": "as_user:Alice@Example", "as_user:*": "as_user:*"} {
		if got, ok := grantAction(in); !ok || got != want {
			t.Fatalf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"AS_USER:alice", "as_user:", "as_user: alice", "as_user:a,b", "bad action", "as_user:sk-ant-api03-" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if got, ok := grantAction(in); ok {
			t.Fatalf("%q accepted as %q", in, got)
		}
	}
}

func TestSubScopeGateAsksForAllUsersOnceAndOnlyForOthers(t *testing.T) {
	calls := 0
	auth := authorizerFunc(func(_ context.Context, _ string, req Authorization) (Decision, error) {
		calls++
		return Decision{Allowed: false, PrincipalID: "alice", Role: roleHuman, Scope: req.Scope, Context: req.Context}, nil
	})
	s := &Service{Auth: auth}
	g := &subScopeGate{s: s, token: "t", action: "read:memories", d: Decision{PrincipalID: "alice"}, space: scopeA}
	own := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, UserID: "alice"}
	other := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, UserID: "bob"}
	if !g.reaches(context.Background(), scopeA) || !g.reaches(context.Background(), own) || calls != 0 {
		t.Fatal("project level or own scope refused, or the authorizer was asked", calls)
	}
	first := g.reaches(context.Background(), other)
	second := g.reaches(context.Background(), other)
	if first || second || calls != 1 {
		t.Fatal("another user's scope reached, or asked more than once", calls)
	}
}
