package memory

import "testing"

// newInstalledScopeEnv is newUserScopeEnv on a database with the rights of a real install: a statement
// that only a table owner may run passes in the other fixtures and fails here, as on a person's server.
func newInstalledScopeEnv(t *testing.T) *userScopeEnv {
	t.Helper()
	admin, _, app := shippedRolesPostgres(t)
	return userScopeEnvOn(t, admin, app)
}
