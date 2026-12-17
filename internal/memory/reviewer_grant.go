package memory

// ReviewerPrincipal is the host AI reviewer's own principal (`arkism capture review`, ARKISM_REVIEW_TOKEN_FILE).
// The review-classifier trainer leaves its calls out by this name (-train-review-exclude).
const ReviewerPrincipal = "arkism-memory-reviewer"

// ReviewerActions are the only grants the host AI reviewer needs, as a service principal: list the waiting
// candidates (review), record a risk call on one (classify), and read the memories it compares a candidate
// with (search, read, and the conflict relation). The database grants cover the audit and trace rows those
// reads write. It holds no transition, write or delete grant, so it cannot approve, reject or change a
// memory; a person (or the dream, under the worker's own grant) still decides. The classifier role cannot
// run the review: the list and search write audit rows its database guard refuses.
// The desktop app issues exactly this list (desktop/src-tauri/src/runtime.rs REVIEWER_ACTIONS).
var ReviewerActions = []string{"db:read", "db:write", reviewAction, "classify:memory_candidates", "search:memories", "context:read", "read:memories", "read:memory_relations"}
