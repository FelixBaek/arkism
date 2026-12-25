package memory

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type publicationGate struct {
	scope      Scope
	configured bool
}

// Rapid publication can conflict with every retry of a search's final SSI
// validation on memory_records. Coordinate the two phases across daemons.
// An API without a local dynamics plan can still share a database with a
// publisher. Join the gate on retry only, keeping its usual path unchanged.
func (s *Service) searchPublicationTransaction(ctx context.Context, scope Scope, fn func(context.Context, Tx) error) error {
	p, ok := s.Repo.(*Postgres)
	if !ok || p.tx != nil {
		return s.Repo.Transaction(ctx, fn)
	}
	gate := publicationGate{scope: scope, configured: s.DynamicsLoad.configured(scope)}
	return p.runTransaction(ctx, pgx.Serializable, &gate, "", fn)
}

func searchPublicationKey(scope Scope) (int64, error) {
	encoded, err := json.Marshal(scope)
	if err != nil {
		return 0, ErrInvalid
	}
	sum := sha256.Sum256(append([]byte("arkism/search-publication/"), encoded...))
	return int64(binary.BigEndian.Uint64(sum[:8])), nil
}

// Acquire on the transaction's own session BEFORE BEGIN. Waiting inside
// Serializable would pin a snapshot that predates the preceding writer's commit.
func (p *Postgres) lockSearchPublication(ctx context.Context, scope Scope) (*pgxpool.Conn, func(), error) {
	key, err := searchPublicationKey(scope)
	if err != nil {
		return nil, nil, err
	}
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return nil, nil, ErrUnavailable
	}
	if _, err = conn.Exec(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		// A canceled statement may already have taken the session lock.
		_ = conn.Hijack().Close(ctx)
		return nil, nil, ErrUnavailable
	}
	release := func() {
		cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var released bool
		if err := conn.QueryRow(cleanup, "SELECT pg_advisory_unlock($1)", key).Scan(&released); err != nil || !released {
			_ = conn.Hijack().Close(cleanup)
			return
		}
		conn.Release()
	}
	return conn, release, nil
}
