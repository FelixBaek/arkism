package memory

import (
	"context"
	"errors"
	"testing"
)

func TestSkillPageAuthorization(t *testing.T) {
	f := newFixture(t)
	checkSkillListPages(t, f, nil)
	// Four active rows including the broken one. A resource-sensitive
	// policy must see every ID even if the text filter excludes it.
	for _, tc := range []struct {
		only  bool
		calls int64
	}{{false, 5}, {true, 3}} {
		auth := &countingAuth{inner: f.auth, only: tc.only}
		f.svc.Auth = auth
		page, err := f.svc.listSkillsMatching(testCtx, f.human, scopeA, 500, "", "gamma", false)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != "gamma" || auth.calls.Load() != tc.calls {
			t.Fatal(tc, err, auth.calls.Load())
		}
	}
	f.svc.Auth = &revokingSkillPageAuth{countingAuth: countingAuth{inner: f.auth, only: true}}
	page, err := f.svc.ListSkills(testCtx, f.human, scopeA, 500, "")
	if !errors.Is(err, ErrDenied) || len(page.Items) != 0 || len(page.Withheld) != 0 || page.NextCursor != "" {
		t.Fatal("revoked page exposed", err)
	}
}

func TestPostgresSkillPageWithholdsMissingAndHidden(t *testing.T) {
	p := isolatedPostgres(t)
	if err := p.Insert(testCtx, colSkillVersions, Record{ID: "hidden", Scope: scopeB, Status: statusActive}); err != nil {
		t.Fatal(err)
	}
	token := testPrincipalToken("catalog-reader")
	if err := p.ProvisionPrincipal(testCtx, PrincipalGrant{PrincipalID: "catalog-reader", Role: roleHuman, Token: token, OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, Actions: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	app := restrictedPostgres(t, p)
	ctx := ContextWithPostgresToken(testCtx, token)
	// Scope A excludes the version by predicate. In B it exists but
	// remains invisible to this token under row-level security.
	for _, scope := range []Scope{scopeA, scopeB} {
		rows := []Record{{ID: "one", ActiveVersion: "missing"}, {ID: "two", ActiveVersion: "hidden"}}
		var out SkillPage
		err := app.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			versions, err := skillPageVersions(ctx, tx, scope, rows)
			if err != nil {
				return err
			}
			if len(versions) != 0 {
				t.Fatal("inaccessible version read")
			}
			return fillSkillPage(ctx, tx, scope, rows, "", &out)
		})
		if err != nil || len(out.Items) != 0 || len(out.Withheld) != 2 || out.Withheld[0] != "one" || out.Withheld[1] != "two" {
			t.Fatal(err, out.Withheld)
		}
	}
}

type revokingSkillPageAuth struct{ countingAuth }

func (a *revokingSkillPageAuth) Authorize(ctx context.Context, token string, request Authorization) (Decision, error) {
	if a.calls.Load() >= 2 {
		return Decision{}, ErrDenied
	}
	return a.countingAuth.Authorize(ctx, token, request)
}
