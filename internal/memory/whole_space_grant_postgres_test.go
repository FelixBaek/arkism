//go:build linux

package memory

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func (e *userScopeEnv) refusal(t *testing.T, token, method, path, body string) (code int, detail string) {
	t.Helper()
	req, err := http.NewRequest(method, e.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct{ Detail string }
	if err = json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(method, path, err)
	}
	return res.StatusCode, out.Detail
}

// A person registered with every action but without --users '*' reaches the space, yet not what covers everyone's
// records: the refusal names the grant that is missing, and only when that is the one missing. With it, the same
// calls go through. Rights of a real install.
func TestPostgresWholeSpaceRefusalNamesTheGrant(t *testing.T) {
	e := newInstalledScopeEnv(t)
	home := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "home"}
	owner, reader := testPrincipalToken("documented owner"), testPrincipalToken("reader")
	e.grant(t, home, "home:owner", roleHuman, owner, "*")
	e.grant(t, home, "home:reader", roleHuman, reader, "db:read", "db:write", "read:memories")
	own := home
	own.UserID = "home:owner"
	e.remember(t, owner, owner, own, "The owner keeps the quokka keys in the hall")
	calls := [][3]string{
		{"GET", "/v1/retrieval-traces?" + userScopeQuery(home), ""},
		{"POST", spacePath(home, "/rename"), `{"project_id":"home2","execute":false}`},
		{"DELETE", spacePath(home, "/memories?confirm=home"), ""},
		{"DELETE", spacePath(home, "?confirm=home"), ""},
	}
	for _, c := range calls {
		if code, detail := e.refusal(t, owner, c[0], c[1], c[2]); code != 403 || !strings.Contains(detail, "as_user:*") {
			t.Fatal(c, code, detail)
		}
		if code, detail := e.refusal(t, reader, c[0], c[1], c[2]); code != 403 || strings.Contains(detail, "as_user:*") {
			t.Fatal("somebody without the action itself is told about another grant", c, code, detail)
		}
	}
	e.grant(t, home, "home:owner", roleHuman, owner, "*", AsUserAction+"*")
	for _, c := range calls {
		if code, detail := e.refusal(t, owner, c[0], c[1], c[2]); code != 200 {
			t.Fatal(c, code, detail)
		}
	}
	if left := e.levelRows(t, colMemories, home); len(left) != 0 {
		t.Fatal(left)
	}
}
