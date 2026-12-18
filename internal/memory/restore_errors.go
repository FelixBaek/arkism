package memory

import "fmt"

// Restore states that stop the API from starting. Each wraps ErrUnavailable,
// so callers that only test for it behave as before; memoryd names the
// command that clears each one.
var (
	// ErrRestoredBlobsPending: the file directory holds a restore manifest
	// (.restore-pending) that memoryd --adopt-restored-blobs has not adopted.
	ErrRestoredBlobsPending = fmt.Errorf("restored files await adoption: %w", ErrUnavailable)
	// ErrBlobStoreOtherDatabase: the file directory is bound to another
	// database, as after loading a dump into a new database.
	ErrBlobStoreOtherDatabase = fmt.Errorf("file directory is bound to another database: %w", ErrUnavailable)
	// ErrRecoveryWritesPaused: the recovery write gate is paused.
	ErrRecoveryWritesPaused = fmt.Errorf("recovery write gate is paused: %w", ErrUnavailable)
	// ErrRestoreReviewPending: a restored database waits for its deletion
	// replay to be reviewed.
	ErrRestoreReviewPending = fmt.Errorf("restore review pending: %w", ErrUnavailable)
	// ErrNativeRestoreReviewPending: a restored database waits for native
	// recovery reconciliation.
	ErrNativeRestoreReviewPending = fmt.Errorf("native restore review pending: %w", ErrUnavailable)
)
