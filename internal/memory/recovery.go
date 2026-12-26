package memory

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/FelixBaek/arkism/internal/buildinfo"
)

// SetRecoveryMode (postgres.go) restricts job claims to erasure jobs. Recovery
// never initializes the schema; a restored database must already contain it.

// recoveryCollections are the records a deletion can be repeated for: the listener reads and deletes no other.
var recoveryCollections = []string{"sources", colMemories, "memory_candidates"}

// RecoveryHandler exposes only the existing authorized deletion workflow, and no content.
// It must be bound to loopback. Readiness deliberately remains unavailable so
// this process cannot be mistaken for a restored production API.
func RecoveryHandler(s *Service) http.Handler {
	normal := handlerMode(s, 45*time.Second, true)
	mux := http.NewServeMux()
	for _, col := range recoveryCollections {
		for _, pattern := range []string{"GET /v1/" + col + "/{id}", "DELETE /v1/" + col + "/{id}", "GET /v1/" + col + "/{id}/deletion", "POST /v1/" + col + "/{id}/deletion/retry"} {
			mux.Handle(pattern, normal)
		}
	}
	for _, pattern := range []string{
		"POST /v1/privacy/deletions",
		"GET /v1/privacy/deletions/{id}",
		"POST /v1/privacy/deletions/runtime/claim",
		"POST /v1/privacy/deletions/{id}/runtime-receipt",
		"POST /v1/privacy/deletions/{id}/advance",
		"POST /v1/session-archives/expire",
	} {
		mux.Handle(pattern, normal)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		h := buildinfo.Current()
		h.Status = "recovery"
		writeJSON(w, http.StatusOK, h)
	})
	mux.HandleFunc("GET /recovery-identity", func(w http.ResponseWriter, r *http.Request) {
		store, ok := s.Repo.(interface {
			RecoveryIdentity(context.Context) (RestoredRecoveryIdentity, error)
		})
		if !ok {
			respond(w, nil, ErrUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		identity, err := store.RecoveryIdentity(ctx)
		respond(w, identity, err)
	})
	mux.HandleFunc("GET /recovery-spaces", func(w http.ResponseWriter, r *http.Request) {
		if bearer(r) == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="arkism"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "authentication_required"})
			return
		}
		store, ok := s.Repo.(interface {
			RecoverySpaces(context.Context) ([]Scope, error)
		})
		if !ok {
			respond(w, nil, ErrUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(ContextWithPostgresToken(r.Context(), bearer(r)), 45*time.Second)
		defer cancel()
		spaces, err := store.RecoverySpaces(ctx) // row security decides which ones this token opens
		respond(w, map[string]any{"spaces": spaces}, err)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) { respond(w, nil, ErrUnavailable) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-ID", ID())
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

// recoveryRecord answers GET for one record with its reference alone. Who repeats a deletion needs the
// revision, not the content, and has to reach a memory whose source is gone or has expired too: Get refuses
// to show that one.
func (s *Service) recoveryRecord(w http.ResponseWriter, r *http.Request) {
	scope, found := scopeQuery(r), Ref{Collection: r.PathValue("collection"), ID: r.PathValue("id")}
	if !slices.Contains(recoveryCollections, found.Collection) {
		respond(w, nil, ErrInvalid)
		return
	}
	action := "read:" + found.Collection
	actor, err := s.authorize(r.Context(), bearer(r), action, scope, found.ID, "")
	if err != nil {
		respond(w, nil, err)
		return
	}
	err = s.Repo.Transaction(r.Context(), func(ctx context.Context, tx Tx) error {
		record, err := tx.Get(ctx, found.Collection, scope, found.ID)
		if err != nil {
			return err
		}
		if record.PrivacyQuarantined {
			return ErrNotFound
		}
		found.Revision = record.Revision
		return audit(ctx, tx, scope, actor.PrincipalID, action, found.ID)
	})
	respond(w, found, err)
}
