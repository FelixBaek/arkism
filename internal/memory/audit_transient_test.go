package memory

import (
	"context"
	"errors"
	"testing"
)

// abortedTx fails the settings read with a serialization conflict, as Postgres does; every later
// statement of that transaction then answers 25P02, which pgErr maps to plain ErrUnavailable.
type abortedTx struct {
	Tx
	inserts int
}

func (*abortedTx) Get(context.Context, string, Scope, string) (Record, error) {
	return Record{}, transientTransactionError{}
}
func (t *abortedTx) Insert(context.Context, string, Record) error { t.inserts++; return ErrUnavailable }

func TestAuditKeepsTransientSettingsReadRetryable(t *testing.T) {
	tx := &abortedTx{}
	err := audit(context.Background(), tx, Scope{WorkspaceID: "w", ProjectID: "p"}, "actor", "search", "id")
	var transient transientTransactionError
	if !errors.As(err, &transient) || tx.inserts != 0 {
		t.Fatalf("err=%v retryable=%v inserts=%d", err, errors.As(err, &transient), tx.inserts)
	}
}
