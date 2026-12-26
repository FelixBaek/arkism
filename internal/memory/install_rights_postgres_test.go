package memory

import "testing"

// newInstalledScopeEnv is newUserScopeEnv on a database with the rights of a real install: a statement
// that only a table owner may run passes in the other fixtures and fails here, as on a person's server.
func newInstalledScopeEnv(t *testing.T) *userScopeEnv {
	t.Helper()
	admin, _, app := shippedRolesPostgres(t)
	return userScopeEnvOn(t, admin, app)
}

func (e *userScopeEnv) grant(t *testing.T, space Scope, id, role, token string, actions ...string) {
	t.Helper()
	if err := e.admin.ProvisionPrincipal(testCtx, PrincipalGrant{PrincipalID: id, OrganizationID: space.WorkspaceID, ProjectID: space.ProjectID, Role: role, Token: token, Actions: actions}); err != nil {
		t.Fatal(err)
	}
}

func ownersScope(space Scope) Scope {
	space.UserID = "team:owner"
	return space
}
