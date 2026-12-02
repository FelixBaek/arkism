package memory

import (
	"context"
	"testing"
	"time"
)

func TestPostgresSearchPublicationGate(t *testing.T) {
	p := isolatedPostgres(t)
	scope := Scope{WorkspaceID: "default", ProjectID: "default"}
	s := Service{Repo: p, DynamicsLoad: &DynamicsLoadRuntime{ready: true, config: DynamicsLoadConfig{Scopes: []Scope{scope}}}}
	testPublicationRetry(t, &s, p, scope, true)
	testPublicationRetry(t, &Service{Repo: p}, p, scope, false)
}

func testPublicationRetry(t *testing.T, s *Service, p *Postgres, scope Scope, configured bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	attempts := 0
	err := s.searchPublicationTransaction(ctx, scope, func(ctx context.Context, tx Tx) error {
		attempts++
		var level string
		if err := tx.(*Postgres).q().QueryRow(ctx, "SHOW transaction_isolation").Scan(&level); err != nil {
			return err
		}
		if level != "serializable" {
			t.Fatalf("isolation %q", level)
		}
		assertPublicationHeld(t, ctx, p, scope, configured || attempts > 1)
		if attempts == 1 {
			return transientTransactionError{}
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatal(err, attempts)
	}
	// Check all sessions: reacquiring on the same session could mask a leak.
	var held bool
	err = p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype='advisory' AND database=(SELECT oid FROM pg_database WHERE datname=current_database()))`).Scan(&held)
	if err != nil || held {
		t.Fatal("lock after retry and commit", held, err)
	}
}

func assertPublicationHeld(t *testing.T, ctx context.Context, p *Postgres, scope Scope, held bool) {
	t.Helper()
	other := scope
	other.ProjectID = "other"
	_, release, err := p.lockSearchPublication(ctx, other)
	if err != nil {
		t.Fatal("unrelated scope blocked", err)
	}
	release()
	key, err := searchPublicationKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	var acquired bool
	err = p.pool.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", key).Scan(&acquired)
	if err != nil || acquired == held {
		t.Fatalf("other session acquired=%v, expected held=%v, error=%v", acquired, held, err)
	}
}
