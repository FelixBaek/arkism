package memory

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresRestorePublicationPersistsAndFailsClosed(t *testing.T) {
	p := isolatedPostgres(t)
	if err := p.CheckRestorePublication(testCtx); err != nil {
		t.Fatal(err)
	}
	digest := ContentHash("verified manifest")
	if err := p.RequireRestoreReview(testCtx, digest); err != nil {
		t.Fatal(err)
	}
	if err := p.RequireRestoreReview(testCtx, digest); err != nil {
		t.Fatal("retry", err)
	}
	if err := p.RequireRestoreReview(testCtx, ContentHash("other manifest")); !errors.Is(err, ErrConflict) {
		t.Fatal("overwrote pending review", err)
	}
	restricted := restrictedPostgres(t, p)
	if err := restricted.CheckRestorePublication(testCtx); !errors.Is(err, ErrUnavailable) {
		t.Fatal("restricted role missed pending gate", err)
	}
	if err := p.Init(testCtx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), p.pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	reopened := &Postgres{pool: pool, ownsPool: true}
	defer reopened.Close()
	f := newFixture(t)
	f.svc.Repo = reopened // No file directory supplied.
	if err = f.svc.CheckRestorePublication(testCtx); !errors.Is(err, ErrUnavailable) {
		t.Fatal("database reconnect bypassed gate", err)
	}
	normal := httptest.NewServer(Handler(f.svc))
	defer normal.Close()
	recoveryHTTP(t, normal.URL, f.human, "GET", "/healthz", nil, nil, 200)
	for _, path := range []string{"/readyz", "/v1/work-checkpoints/get", "/v1/search"} {
		method := "POST"
		if path == "/readyz" {
			method = "GET"
		}
		recoveryHTTP(t, normal.URL, f.human, method, path, map[string]any{"scope": scopeA}, nil, 503)
	}
	if err = f.svc.WorkOnce(testCtx, f.work); !errors.Is(err, ErrUnavailable) {
		t.Fatal("normal worker claimed work during restore review", err)
	}
	reopened.SetRecoveryMode(true)
	if err = f.svc.WorkOnce(testCtx, f.work); !errors.Is(err, ErrNotFound) {
		t.Fatal("empty recovery worker refused gate", err)
	}
	isolated := httptest.NewServer(RecoveryHandler(f.svc))
	defer isolated.Close()
	recoveryHTTP(t, isolated.URL, f.human, "GET", "/readyz", nil, nil, 503)
	recoveryHTTP(t, isolated.URL, f.agent, "POST", "/v1/session-archives/expire", SessionArchiveExpireInput{Scope: scopeA}, nil, 403)
	empty := isolatedPostgresSchema(t, false)
	if err = empty.CheckRestorePublication(testCtx); err == nil {
		t.Fatal("missing metadata accepted")
	}
}

// Every shipped restore runs as arkism_init, which sees all rows without being a superuser. It must
// neither leave a review nobody can finish nor open a database whose native records need one.
func TestPostgresRestoreReviewWithTheShippedRoles(t *testing.T) {
	_, owner, app := shippedRolesPostgres(t)
	digest := ContentHash("verified manifest")
	if err := owner.RequireRestoreReview(testCtx, digest); err != nil {
		t.Fatal(err)
	}
	if err := app.CheckRestorePublication(testCtx); !errors.Is(err, ErrRestoreReviewPending) {
		t.Fatal("server opened before the review", err)
	}
	if err := app.ReleaseRestoreReview(testCtx); !errors.Is(err, ErrDenied) {
		t.Fatal("the server's role released the review", err)
	}
	if err := owner.ReleaseRestoreReview(testCtx); err != nil {
		t.Fatal(err)
	}
	if err := app.CheckRestorePublication(testCtx); err != nil {
		t.Fatal("a reviewed restore cannot be served", err)
	}
	if err := owner.ReleaseRestoreReview(testCtx); !errors.Is(err, ErrNotFound) {
		t.Fatal("released a review that was not pending", err)
	}
	// Earlier versions left the native marker behind on every restore made as arkism_init.
	if err := setNativeMarker(owner, digest); err != nil {
		t.Fatal(err)
	}
	if err := app.CheckRestorePublication(testCtx); !errors.Is(err, ErrNativeRestoreReviewPending) {
		t.Fatal(err)
	}
	if err := owner.ReleaseRestoreReview(testCtx); err != nil {
		t.Fatal("the leftover marker cannot be cleared", err)
	}
	if err := app.CheckRestorePublication(testCtx); err != nil {
		t.Fatal(err)
	}
	// With native records the review stays, whatever is released.
	if err := owner.Insert(testCtx, colJobs, Record{ID: "native-row", Scope: scopeA, Kind: nativeDynamicsPrefix + "state", Status: JobStatusPending, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if err := owner.RequireRestoreReview(testCtx, digest); err != nil {
		t.Fatal(err)
	}
	if err := owner.ReleaseRestoreReview(testCtx); err != nil {
		t.Fatal(err)
	}
	if err := owner.ReleaseRestoreReview(testCtx); !errors.Is(err, ErrNotFound) {
		t.Fatal("released the review of native records", err)
	}
	if err := app.CheckRestorePublication(testCtx); !errors.Is(err, ErrNativeRestoreReviewPending) {
		t.Fatal("native records served without their review", err)
	}
}

func setNativeMarker(p *Postgres, digest string) error {
	_, err := p.pool.Exec(testCtx, `INSERT INTO memory_storage_metadata(key,value) VALUES($1,$2)`, nativeRecoveryPendingKey, []byte(digest))
	return err
}
