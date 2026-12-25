package memory

import (
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestPostgresRecoveryIdentity(t *testing.T) {
	admin := isolatedPostgres(t)
	app := restrictedPostgres(t, admin)
	handler := RecoveryHandler(&Service{Repo: app})
	checkUnavailable := func() {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/recovery-identity", nil))
		if w.Code != 503 {
			t.Fatalf("invalid metadata accepted: %d", w.Code)
		}
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
		var health struct{ Status string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &health) != nil || health.Status != "recovery" {
			t.Fatalf("liveness changed: %d %s", w.Code, w.Body.String())
		}
	}
	var seed []byte
	if err := admin.q().QueryRow(testCtx, `SELECT value FROM memory_storage_metadata WHERE key='storage_identity'`).Scan(&seed); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	manifest := ContentHash("identity test restore")
	for _, want := range []string{"", manifest} { // no review is pending: that is an answer, not a failure
		if want != "" {
			if err := admin.RequireRestoreReview(testCtx, manifest); err != nil {
				t.Fatal(err)
			}
		}
		var got RestoredRecoveryIdentity
		recoveryHTTP(t, server.URL, "", "GET", "/recovery-identity", nil, &got, 200)
		if got.RestoreManifest != want || got.RestoredIdentity != hex.EncodeToString(seed) {
			t.Fatalf("wrong live identity %+v", got)
		}
	}
	for _, key := range []string{"storage_identity", "restore_review_pending"} {
		original := seed
		if key == "restore_review_pending" {
			original = []byte(manifest)
		}
		if _, err := admin.q().Exec(testCtx, `UPDATE memory_storage_metadata SET value=$1 WHERE key=$2`, []byte("broken"), key); err != nil {
			t.Fatal(err)
		}
		checkUnavailable()
		if _, err := admin.q().Exec(testCtx, `UPDATE memory_storage_metadata SET value=$1 WHERE key=$2`, original, key); err != nil {
			t.Fatal(err)
		}
	}
}

// The recovery listener names the spaces that a token opens and that hold something, whoever wrote it. A
// name that only has grants is no space of the backup, and a token of later opens none.
func TestPostgresRecoverySpaces(t *testing.T) {
	_, owner, app := shippedRolesPostgres(t)
	now := time.Now().UTC()
	for _, scope := range []Scope{{WorkspaceID: "home", ProjectID: "shared"}, {WorkspaceID: "home", ProjectID: "personal", UserID: "somebody"}, {WorkspaceID: "home", ProjectID: "closed"}} {
		if err := owner.Insert(testCtx, colJobs, Record{ID: "row-" + scope.ProjectID, Scope: scope, Revision: 1, Status: "active", Kind: "fact", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	token := testPrincipalToken("recovery-owner")
	for _, project := range []string{"shared", "personal", "only-grants"} {
		if err := owner.ProvisionPrincipal(testCtx, PrincipalGrant{PrincipalID: "owner", Role: roleHuman, Token: token, OrganizationID: "home", ProjectID: project, Actions: []string{"*", AsUserAction + "*"}}); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(RecoveryHandler(&Service{Repo: app}))
	defer server.Close()
	for given, want := range map[string][]Scope{token: {{WorkspaceID: "home", ProjectID: "personal"}, {WorkspaceID: "home", ProjectID: "shared"}}, testPrincipalToken("of later"): {}} {
		var got struct{ Spaces []Scope }
		recoveryHTTP(t, server.URL, given, "GET", "/recovery-spaces", nil, &got, 200)
		if !reflect.DeepEqual(got.Spaces, want) {
			t.Errorf("spaces %+v, want %+v", got.Spaces, want)
		}
	}
	recoveryHTTP(t, server.URL, "", "GET", "/recovery-spaces", nil, nil, 401)
}
