package memory

import (
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// installedPostgres is a database as a real install has it: tools/roles.sql made its roles and grants,
// arkism_init migrated it and owns its tables, and app holds what arkism_app holds and no more. A
// statement that only a table owner may run passes in the other fixtures and fails here, as it would
// on a person's server. The test server shares the two roles, so their passwords stay as they are.
func installedPostgres(t *testing.T) (admin, app *Postgres) {
	t.Helper()
	admin = isolatedPostgresSchema(t, false)
	raw, err := os.ReadFile("../../tools/roles.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := []string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, " PASSWORD ") {
			sql = append(sql, line)
		}
	}
	database := pgx.Identifier{admin.pool.Config().ConnConfig.Database}.Sanitize()
	schemaExec(t, admin, strings.ReplaceAll(strings.Join(sql, "\n"), "DATABASE arkism", "DATABASE "+database))
	if err = schemaRolePostgres(t, admin, "arkism_init").Init(testCtx); err != nil {
		t.Fatal(err)
	}
	return admin, schemaRolePostgres(t, admin, "arkism_app")
}

// newInstalledScopeEnv is newUserScopeEnv on a database with the rights of a real install.
func newInstalledScopeEnv(t *testing.T) *userScopeEnv {
	t.Helper()
	admin, app := installedPostgres(t)
	return userScopeEnvOn(t, admin, app)
}
