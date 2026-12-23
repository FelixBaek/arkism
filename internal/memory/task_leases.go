package memory

// Task leases: a short lock an agent takes on a file or task of one space so
// two agents do not change the same thing at once (migration 0014).
//
// Acquire is one INSERT ... ON CONFLICT DO UPDATE that takes the row only when
// its lease ran out or the caller already holds it (which renews it). When it
// returns no row someone else holds the lease, and the answer names that
// holder and when the lease ends. Release deletes the row only for its holder.
// The holder is built by the server from the authenticated principal plus the
// caller's agent and session labels, so one principal can never act as
// another. A lease is coordination data: it grants no write, approval or
// deletion power, and nothing else in the server checks it.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	TaskLeaseDefaultTTLSeconds = 300
	TaskLeaseMinTTLSeconds     = 10
	TaskLeaseMaxTTLSeconds     = 3600
	taskLeaseKeyMax            = 512
	taskLeaseListMax           = 200
)

type TaskLease struct {
	ResourceKey string    `json:"resource_key"`
	Holder      string    `json:"holder"`
	AcquiredAt  time.Time `json:"acquired_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type TaskLeaseInput struct {
	Scope       Scope  `json:"scope"`
	ResourceKey string `json:"resource_key"`
	TTLSeconds  int    `json:"ttl_seconds,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
}

// TaskLeaseAcquireOutput: acquired says whether the caller holds the lease
// now; lease is the caller's lease, or the other holder's when it did not.
type TaskLeaseAcquireOutput struct {
	Acquired  bool      `json:"acquired"`
	Lease     TaskLease `json:"lease"`
	Authority string    `json:"authority"`
}

type TaskLeaseReleaseOutput struct {
	Released  bool   `json:"released"`
	Authority string `json:"authority"`
}

type TaskLeaseListOutput struct {
	Items     []TaskLease `json:"items"`
	Authority string      `json:"authority"`
}

// TaskLeaseStore is the optional repository extension that keeps leases.
// Acquire returns the lease row after the call and whether holder owns it.
// Release reports whether holder's row was deleted and, when another holder
// owns the key, that holder's lease.
type TaskLeaseStore interface {
	AcquireTaskLease(ctx context.Context, scope Scope, key, holder string, ttl time.Duration) (TaskLease, bool, error)
	ReleaseTaskLease(ctx context.Context, scope Scope, key, holder string) (bool, *TaskLease, error)
	ListTaskLeases(ctx context.Context, scope Scope, limit int) ([]TaskLease, error)
}

// validTaskLeaseLabel checks an optional agent or session label.
func validTaskLeaseLabel(s string) bool {
	return s == "" || validWorkCheckpointString(s, 128)
}

// taskLeaseHolder joins the principal, agent and session, each escaped, so
// the parts can never be shifted into one another.
func taskLeaseHolder(principal, agent, session string) string {
	return url.QueryEscape(principal) + "|" + url.QueryEscape(agent) + "|" + url.QueryEscape(session)
}

// leaseCaller checks the input and authorizes a lease call, returning the
// caller's holder identity.
func (s *Service) leaseCaller(ctx context.Context, token string, in TaskLeaseInput) (string, TaskLeaseStore, error) {
	if err := checkFields(scopeRule(in.Scope),
		fieldRule{validWorkCheckpointString(in.ResourceKey, taskLeaseKeyMax), "resource_key", fmt.Sprintf("1 to %d bytes with no space around it", taskLeaseKeyMax)},
		fieldRule{validTaskLeaseLabel(in.SessionID), "session_id", "at most 128 bytes with no space around it"}); err != nil {
		return "", nil, err
	}
	if containsSecret(in.ResourceKey) || containsSecret(structuredText(in.Scope)) {
		return "", nil, ErrSecretDetected
	}
	d, err := s.authorize(ctx, token, "write:"+colWorkCheckpoints, in.Scope, "", "")
	if err != nil {
		return "", nil, err
	}
	if d.Role != roleHuman && d.Role != roleService && d.Role != roleAgent {
		return "", nil, ErrDenied
	}
	store, ok := s.Repo.(TaskLeaseStore)
	if !ok {
		return "", nil, ErrUnavailable
	}
	return taskLeaseHolder(d.PrincipalID, in.Scope.AgentID, in.SessionID), store, nil
}

// AcquireTaskLease takes or renews the lease on one resource key.
func (s *Service) AcquireTaskLease(ctx context.Context, token string, in TaskLeaseInput) (TaskLeaseAcquireOutput, error) {
	if in.TTLSeconds == 0 {
		in.TTLSeconds = TaskLeaseDefaultTTLSeconds
	}
	if in.TTLSeconds < TaskLeaseMinTTLSeconds || in.TTLSeconds > TaskLeaseMaxTTLSeconds {
		return TaskLeaseAcquireOutput{}, invalidf("ttl_seconds: %d to %d", TaskLeaseMinTTLSeconds, TaskLeaseMaxTTLSeconds)
	}
	holder, store, err := s.leaseCaller(ctx, token, in)
	if err != nil {
		return TaskLeaseAcquireOutput{}, err
	}
	lease, mine, err := store.AcquireTaskLease(ctx, in.Scope, in.ResourceKey, holder, time.Duration(in.TTLSeconds)*time.Second)
	if err != nil {
		return TaskLeaseAcquireOutput{}, err
	}
	return TaskLeaseAcquireOutput{Acquired: mine, Lease: lease, Authority: AuthorityDataOnly}, nil
}

// ReleaseTaskLease drops the caller's lease. Another holder's lease is
// refused with 409; a key nobody holds answers released=false.
func (s *Service) ReleaseTaskLease(ctx context.Context, token string, in TaskLeaseInput) (TaskLeaseReleaseOutput, error) {
	holder, store, err := s.leaseCaller(ctx, token, in)
	if err != nil {
		return TaskLeaseReleaseOutput{}, err
	}
	released, other, err := store.ReleaseTaskLease(ctx, in.Scope, in.ResourceKey, holder)
	if err != nil {
		return TaskLeaseReleaseOutput{}, err
	}
	if other != nil {
		return TaskLeaseReleaseOutput{}, reasonError{ErrConflict, "lease held by " + other.Holder + " until " + other.ExpiresAt.UTC().Format(time.RFC3339)}
	}
	return TaskLeaseReleaseOutput{Released: released, Authority: AuthorityDataOnly}, nil
}

// ListTaskLeases returns the space's unexpired leases, soonest to end first.
func (s *Service) ListTaskLeases(ctx context.Context, token string, scope Scope, limit int) (TaskLeaseListOutput, error) {
	out := TaskLeaseListOutput{Items: []TaskLease{}, Authority: AuthorityDataOnly}
	if limit == 0 {
		limit = 50
	}
	if err := checkFields(scopeRule(scope), rangeRule("limit", limit, 1, taskLeaseListMax)); err != nil {
		return out, err
	}
	if _, err := s.authorize(ctx, token, "read:"+colWorkCheckpoints, scope, "", ""); err != nil {
		return out, err
	}
	store, ok := s.Repo.(TaskLeaseStore)
	if !ok {
		return out, ErrUnavailable
	}
	rows, err := store.ListTaskLeases(ctx, scope, limit)
	if err != nil {
		return out, err
	}
	out.Items = append(out.Items, rows...)
	return out, nil
}

func taskLeaseRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/task-leases/acquire", func(w http.ResponseWriter, r *http.Request) {
		var in TaskLeaseInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.AcquireTaskLease(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/task-leases/release", func(w http.ResponseWriter, r *http.Request) {
		var in TaskLeaseInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.ReleaseTaskLease(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
	mux.HandleFunc("GET /v1/task-leases", func(w http.ResponseWriter, r *http.Request) {
		limit := 0
		if v := r.URL.Query().Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				respond(w, nil, checkFields(rangeRule("limit", 0, 1, taskLeaseListMax)))
				return
			}
			limit = n
		}
		out, e := s.ListTaskLeases(r.Context(), bearer(r), scopeQuery(r), limit)
		respond(w, out, e)
	})
}

var _ TaskLeaseStore = (*Postgres)(nil)

// AcquireTaskLease takes the row when it is free, expired or already the
// holder's, in one statement under row-level security (db:write).
func (p *Postgres) AcquireTaskLease(ctx context.Context, scope Scope, key, holder string, ttl time.Duration) (TaskLease, bool, error) {
	if !validScope(scope) || key == "" || holder == "" || ttl <= 0 {
		return TaskLease{}, false, ErrInvalid
	}
	// The row may be released between a lost upsert and the read; try again once.
	for attempt := 0; attempt < 2; attempt++ {
		l := TaskLease{ResourceKey: key}
		err := p.q().QueryRow(ctx, `INSERT INTO task_leases AS l (workspace_id,project_id,resource_key,holder,acquired_at,expires_at)
VALUES($1,$2,$3,$4,statement_timestamp(),statement_timestamp()+make_interval(secs=>$5::double precision))
ON CONFLICT (workspace_id,project_id,resource_key) DO UPDATE SET holder=EXCLUDED.holder,
 acquired_at=CASE WHEN l.holder=EXCLUDED.holder AND l.expires_at>=statement_timestamp() THEN l.acquired_at ELSE EXCLUDED.acquired_at END,
 expires_at=EXCLUDED.expires_at
 WHERE l.expires_at < statement_timestamp() OR l.holder = EXCLUDED.holder
RETURNING holder,acquired_at,expires_at`, scope.WorkspaceID, scope.ProjectID, key, holder, ttl.Seconds()).Scan(&l.Holder, &l.AcquiredAt, &l.ExpiresAt)
		if err == nil {
			return utcLease(l), true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return TaskLease{}, false, pgErr(err)
		}
		other, err := p.taskLease(ctx, scope, key)
		if err == nil {
			return other, false, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return TaskLease{}, false, err
		}
	}
	return TaskLease{}, false, ErrConflict
}

// ReleaseTaskLease deletes holder's row; a row of another holder is returned untouched.
func (p *Postgres) ReleaseTaskLease(ctx context.Context, scope Scope, key, holder string) (bool, *TaskLease, error) {
	if !validScope(scope) || key == "" || holder == "" {
		return false, nil, ErrInvalid
	}
	tag, err := p.q().Exec(ctx, `DELETE FROM task_leases WHERE workspace_id=$1 AND project_id=$2 AND resource_key=$3 AND holder=$4`,
		scope.WorkspaceID, scope.ProjectID, key, holder)
	if err != nil {
		return false, nil, pgErr(err)
	}
	if tag.RowsAffected() > 0 {
		return true, nil, nil
	}
	other, err := p.taskLease(ctx, scope, key)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil, nil
	case err != nil:
		return false, nil, err
	}
	return false, &other, nil
}

func (p *Postgres) taskLease(ctx context.Context, scope Scope, key string) (TaskLease, error) {
	l := TaskLease{ResourceKey: key}
	err := p.q().QueryRow(ctx, `SELECT holder,acquired_at,expires_at FROM task_leases WHERE workspace_id=$1 AND project_id=$2 AND resource_key=$3`,
		scope.WorkspaceID, scope.ProjectID, key).Scan(&l.Holder, &l.AcquiredAt, &l.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return TaskLease{}, ErrNotFound
	}
	if err != nil {
		return TaskLease{}, pgErr(err)
	}
	return utcLease(l), nil
}

// ListTaskLeases reads the space's unexpired leases under row-level security (db:read).
func (p *Postgres) ListTaskLeases(ctx context.Context, scope Scope, limit int) ([]TaskLease, error) {
	if !validScope(scope) || limit < 1 || limit > taskLeaseListMax {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT resource_key,holder,acquired_at,expires_at FROM task_leases
WHERE workspace_id=$1 AND project_id=$2 AND expires_at > statement_timestamp() ORDER BY expires_at, resource_key LIMIT $3`,
		scope.WorkspaceID, scope.ProjectID, limit)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []TaskLease{}
	for rows.Next() {
		var l TaskLease
		if err := rows.Scan(&l.ResourceKey, &l.Holder, &l.AcquiredAt, &l.ExpiresAt); err != nil {
			return nil, ErrUnavailable
		}
		out = append(out, utcLease(l))
	}
	return out, pgErr(rows.Err())
}

func utcLease(l TaskLease) TaskLease {
	l.AcquiredAt, l.ExpiresAt = l.AcquiredAt.UTC(), l.ExpiresAt.UTC()
	return l
}

// MemoryTaskLeases keeps leases in process memory with the same rules as the
// table; the in-memory test repository uses it.
type MemoryTaskLeases struct {
	mu   sync.Mutex
	rows map[string]TaskLease
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func memoryLeaseKey(scope Scope, key string) string {
	return url.QueryEscape(scope.WorkspaceID) + "|" + url.QueryEscape(scope.ProjectID) + "|" + key
}

func (m *MemoryTaskLeases) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

func (m *MemoryTaskLeases) AcquireTaskLease(_ context.Context, scope Scope, key, holder string, ttl time.Duration) (TaskLease, bool, error) {
	if !validScope(scope) || key == "" || holder == "" || ttl <= 0 {
		return TaskLease{}, false, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]TaskLease{}
	}
	now, k := m.now(), memoryLeaseKey(scope, key)
	current, held := m.rows[k]
	live := held && !current.ExpiresAt.Before(now)
	if live && current.Holder != holder {
		return current, false, nil
	}
	next := TaskLease{ResourceKey: key, Holder: holder, AcquiredAt: now, ExpiresAt: now.Add(ttl)}
	if live {
		next.AcquiredAt = current.AcquiredAt
	}
	m.rows[k] = next
	return next, true, nil
}

func (m *MemoryTaskLeases) ReleaseTaskLease(_ context.Context, scope Scope, key, holder string) (bool, *TaskLease, error) {
	if !validScope(scope) || key == "" || holder == "" {
		return false, nil, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memoryLeaseKey(scope, key)
	current, held := m.rows[k]
	switch {
	case !held:
		return false, nil, nil
	case current.Holder != holder:
		return false, &current, nil
	}
	delete(m.rows, k)
	return true, nil, nil
}

func (m *MemoryTaskLeases) ListTaskLeases(_ context.Context, scope Scope, limit int) ([]TaskLease, error) {
	if !validScope(scope) || limit < 1 || limit > taskLeaseListMax {
		return nil, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now, prefix := m.now(), memoryLeaseKey(scope, "")
	out := []TaskLease{}
	for k, l := range m.rows {
		if strings.HasPrefix(k, prefix) && l.ExpiresAt.After(now) {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b TaskLease) int {
		if c := a.ExpiresAt.Compare(b.ExpiresAt); c != 0 {
			return c
		}
		return strings.Compare(a.ResourceKey, b.ResourceKey)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
