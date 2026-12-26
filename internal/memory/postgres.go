package memory

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type pgQuery interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Postgres struct {
	memoryObservedAt time.Time
	pool             *pgxpool.Pool
	tx               pgx.Tx
	erasureOnly      bool
	tokenHash        string
	ownsPool         bool
	// vectorMaxDistance > 0 keeps weak nearest neighbours out of the vector lane; see pgVectorCut.
	vectorMaxDistance float64
	// spaceKeys opens and seals the bodies of encrypted spaces (space_keys.go); nil holds no KEK.
	spaceKeys *SpaceKeys
	// spaceGuard caches, for a store without a KEK, that its role can read namespace_keys
	// (space_seal.go). Views and transactions share the parent's guard.
	spaceGuard *spaceWriteGuard
	// vectorIndexMinScope is the scope size from which the memories vector lane uses the HNSW
	// index; 0 means DefaultVectorIndexMinScope and a negative value always scans exactly.
	vectorIndexMinScope int
	// retentionRows is the execute-mode retention batch size; 0 means DefaultRetentionBatch.
	retentionRows int
	// page holds payloads read ahead for one group of a skill list (postgres_skill_page.go).
	page *readAhead
}

var _ Tx = (*Postgres)(nil)

func NewPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, ErrInvalid
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, &StoreProblem{"MEMORY_DATABASE_URL is not a PostgreSQL address such as postgres://user:password@host:5432/database", ErrUnavailable}
	}
	// Bound each process independently of host CPU count. Explicit DSN pool
	// parameters remain authoritative for dedicated server deployments.
	if _, ok := cfg.ConnConfig.RuntimeParams["application_name"]; !ok {
		cfg.ConnConfig.RuntimeParams["application_name"] = "arkism"
	}
	if !strings.Contains(dsn, "pool_max_conns") {
		cfg.MaxConns = 10
	}
	if !strings.Contains(dsn, "pool_max_conn_lifetime") {
		cfg.MaxConnLifetime = time.Hour
	}
	if !strings.Contains(dsn, "pool_max_conn_idle_time") {
		cfg.MaxConnIdleTime = 5 * time.Minute
	}
	// Private application schema; Supabase installs vector in extensions.
	cfg.ConnConfig.RuntimeParams["search_path"] = "arkism,extensions,pg_catalog"
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, connectProblem(err)
	}
	if err = p.Ping(ctx); err != nil {
		p.Close()
		return nil, connectProblem(err)
	}
	return &Postgres{pool: p, ownsPool: true, spaceGuard: &spaceWriteGuard{}}, nil
}
func (p *Postgres) SetRecoveryMode(enabled bool) { p.erasureOnly = enabled }

// DefaultVectorMaxDistance is the daemon's vector-lane cutoff when MEMORY_VECTOR_MAX_DISTANCE is
// unset. Measured on 72 mixed Korean/English memories with the documented local embedder and query
// prefix: the right memory for 15 reworded questions sat at cosine distance 0.29-0.495, the nearest
// memory for 11 unrelated questions at 0.508-0.655. Without a cutoff an unrelated question still
// returned its nearest neighbours and no hit carried the VectorMatch evidence hosts rely on.
// VectorMaxDistance is the value the daemon uses once it knows the embedder.
const DefaultVectorMaxDistance = 0.5

// defaultModelMaxDistance is the cutoff for OllamaDefaultModel. Measured on 197 mixed Korean/English
// memories with 143 questions that have an answer and 23 that have none: 0.55 finds more reworded
// questions than 0.50 and answers no more of the unanswerable ones, 0.60 and 0.65 answer three to
// five times as many of those.
const defaultModelMaxDistance = 0.55

// VectorMaxDistance is the cutoff for an embedding space when MEMORY_VECTOR_MAX_DISTANCE is unset.
// shortcut: only the default model is measured; set the variable for another embedder.
func VectorMaxDistance(space string) float64 {
	if defaultModelSpace(space) {
		return defaultModelMaxDistance
	}
	return DefaultVectorMaxDistance
}

// SetVectorMaxDistance sets the cosine distance above which a vector-only match is not
// returned. The value belongs to one embedding space (measured per model); 0 disables it.
func (p *Postgres) SetVectorMaxDistance(d float64) { p.vectorMaxDistance = d }
func (p *Postgres) Close() {
	if p != nil && p.pool != nil && p.ownsPool {
		p.pool.Close()
	}
}
func (p *Postgres) q() pgQuery {
	if p.tx != nil {
		return p.tx
	}
	return postgresQuery{store: p}
}

func (p *Postgres) SearchReady(ctx context.Context) error {
	if err := checkSchemaHistory(ctx, p.q(), schemaMigrations(), true); err != nil {
		return err
	}
	return p.checkSearchSchema(ctx)
}

func (p *Postgres) checkSearchSchema(ctx context.Context) error {
	var ok bool
	if err := p.q().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname='vector') AND to_regclass('arkism.memory_records') IS NOT NULL AND to_regclass('arkism.memory_storage_metadata') IS NOT NULL AND to_regclass('arkism.memory_records_fts') IS NOT NULL AND to_regclass('arkism.memory_records_keywords') IS NOT NULL AND to_regclass('arkism.memory_records_search_tokens') IS NOT NULL
AND (SELECT count(*)=5 AND bool_and(relrowsecurity AND relforcerowsecurity) FROM pg_class WHERE oid=ANY(ARRAY[to_regclass('arkism.memory_records'),to_regclass('arkism.execution_traces'),to_regclass('arkism.source_events'),to_regclass('arkism.entities'),to_regclass('arkism.relations')]))
AND to_regclass('arkism.principals') IS NOT NULL AND to_regclass('arkism.principal_permissions') IS NOT NULL`).Scan(&ok); err != nil || !ok {
		return schemaFailure("incomplete: the pgvector extension, a search index or row-level security is missing; run --init-db with the migration owner")
	}
	return p.checkRecoveryWriteGateSchema(ctx)
}

// payload and doc hold the same storage document (see storecodec.go):
// payload is the exact bytes the service decodes, doc the queryable jsonb.
func encodeRecord(r Record) ([]byte, json.RawMessage, error) {
	b, err := storeMarshal(r)
	if err != nil {
		return nil, nil, err
	}
	return b, storageDoc(b), nil
}

// storageDoc is the doc column for a payload: the payload without the embedding
// vector, which the embedding column holds. As 1,024 numbers in text the vector
// was about 85% of a memory's doc, and every search and list filter on doc
// detoasted it for each row of the scope. A payload without one is used as is.
func storageDoc(payload []byte) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil || len(fields["embedding"]) == 0 {
		return json.RawMessage(payload)
	}
	var emb map[string]json.RawMessage
	if json.Unmarshal(fields["embedding"], &emb) != nil {
		return json.RawMessage(payload)
	}
	if _, ok := emb["vector"]; !ok {
		return json.RawMessage(payload)
	}
	delete(emb, "vector")
	e, err := json.Marshal(emb)
	if err != nil {
		return json.RawMessage(payload)
	}
	fields["embedding"] = e
	out, err := json.Marshal(fields)
	if err != nil {
		return json.RawMessage(payload)
	}
	return out
}
func pgDecode(b []byte) (Record, error) {
	var r Record
	if err := storeUnmarshal(b, &r); err != nil {
		return r, ErrUnavailable
	}
	return r, nil
}
func pgVector(e *Embedding) (any, any, any, error) {
	if e == nil || len(e.Vector) == 0 {
		return nil, nil, nil, nil
	}
	if len(e.Vector) != VectorDimension {
		return nil, nil, nil, ErrInvalid
	}
	dim := e.Dimension
	if dim == 0 {
		dim = VectorDimension
	}
	if dim != VectorDimension {
		return nil, nil, nil, ErrInvalid
	}
	parts := make([]string, len(e.Vector))
	for i, v := range e.Vector {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, nil, nil, ErrInvalid
		}
		parts[i] = fmt.Sprintf("%g", v)
	}
	return "[" + strings.Join(parts, ",") + "]", e.Space, dim, nil
}

// classifierWriteRefusal identifies the explicit database guard while preserving
// ErrDenied for ordinary callers of the repository.
type classifierWriteRefusal struct{}

func (classifierWriteRefusal) Error() string { return ErrDenied.Error() }
func (classifierWriteRefusal) Unwrap() error { return ErrDenied }

// errStoreBusy: other writers held what the statement waited for.
var errStoreBusy = reasonError{ErrConflict, "busy: other work is writing right now; try again in a moment"}

func pgErr(err error) error {
	if err == nil {
		return nil
	}
	var e *pgconn.PgError
	if errors.As(err, &e) {
		if e.Code == "23505" {
			return errDuplicateID
		}
		if e.Code == "AK403" { // classifier_write_guard
			return classifierWriteRefusal{}
		}
		// 42501 also covers a missing GRANT; only an RLS refusal is marked, and it stays unavailable.
		if e.Code == "42501" && strings.Contains(e.Message, "row-level security") {
			return rlsRefusal{}
		}
		if e.Code == "40001" || e.Code == "40P01" {
			return transientTransactionError{}
		}
		if e.Code == "55P03" { // a lock_timeout ran out
			return errStoreBusy
		}
		// The caller only answers 503, so the cause is named here; the message may quote data and stays out.
		slog.Warn("PostgreSQL statement failed", "code", e.Code, "routine", e.Routine, "table", e.TableName, "constraint", e.ConstraintName)
	}
	return ErrUnavailable
}
func (p *Postgres) row(ctx context.Context, collection string, s Scope, id string, forUpdate bool) (Record, error) {
	if checkScope(s) != nil || id == "" {
		return Record{}, ErrInvalid
	}
	lock := ""
	if forUpdate {
		lock = " FOR UPDATE"
	} else if b, ok := p.page.payload(collection, s, id); ok {
		return p.decodeIn(ctx, s, b)
	}
	var b []byte
	err := p.q().QueryRow(ctx, `SELECT payload FROM memory_records WHERE collection=$1 AND id=$2 AND workspace_id=$3 AND project_id=$4 AND user_id=$5 AND agent_id=$6`+lock, collection, id, s.WorkspaceID, s.ProjectID, s.UserID, s.AgentID).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, pgErr(err)
	}
	return p.decodeIn(ctx, s, b)
}

func (p *Postgres) decodeIn(ctx context.Context, s Scope, b []byte) (Record, error) {
	r, err := p.decode(ctx, b)
	if err != nil {
		return Record{}, err
	}
	if !sameScope(r.Scope, s) {
		return Record{}, ErrNotFound
	}
	return r, nil
}

func (p *Postgres) Get(ctx context.Context, c string, s Scope, id string) (Record, error) {
	return p.row(ctx, c, s, id, false)
}

// All memory writes in one transaction share one observation boundary.
func (p *Postgres) memoryObservation(col string) time.Time {
	if p.tx == nil || col != colMemories {
		return time.Now()
	}
	if p.memoryObservedAt.IsZero() {
		p.memoryObservedAt = time.Now()
	}
	return p.memoryObservedAt
}

func (p *Postgres) Insert(ctx context.Context, c string, r Record) error {
	if checkScope(r.Scope) != nil || r.ID == "" {
		return ErrInvalid
	}
	if p.tx == nil && slices.Contains(spaceEncryptedCollections, c) {
		// The space-key lookup and the insert share one serializable transaction, so a space
		// whose encryption is turned on meanwhile never keeps a plaintext row (space_seal.go).
		return p.Transaction(ctx, func(ctx context.Context, tx Tx) error { return tx.Insert(ctx, c, r) })
	}
	now := time.Now().UTC()
	if r.Revision <= 0 {
		r.Revision = 1
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = now
	}
	if err := recordMemoryState(c, nil, &r, p.memoryObservation(c)); err != nil {
		return err
	}
	r.Keywords = DocumentKeywords(r.Text, r.Summary, r.Keywords)
	r.KeywordsLower = make([]string, len(r.Keywords))
	for i, k := range r.Keywords {
		r.KeywordsLower[i] = strings.ToLower(k)
	}
	stored, err := p.sealForWrite(ctx, c, r)
	if err != nil {
		return err
	}
	b, j, err := encodeRecord(stored)
	if err != nil {
		return ErrInvalid
	}
	vec, space, dim, err := pgVector(r.Embedding)
	if err != nil {
		return err
	}
	_, err = p.q().Exec(ctx, `INSERT INTO memory_records(collection,id,workspace_id,project_id,user_id,agent_id,revision,status,kind,updated_at,run_at,lease_until,lease_token,attempts,payload,doc,embedding,embedding_space,embedding_dimension,search_tokens) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::vector,$18,$19,$20::tsvector)`, c, r.ID, r.Scope.WorkspaceID, r.Scope.ProjectID, r.Scope.UserID, r.Scope.AgentID, r.Revision, r.Status, r.Kind, r.UpdatedAt, r.RunAt, r.LeaseUntil, r.LeaseToken, r.Attempts, b, j, vec, space, dim, pgSearchTokens(c, stored))
	return pgErr(err)
}
func (p *Postgres) Replace(ctx context.Context, c string, r Record, revision int64) error {
	if p.tx == nil {
		return p.Transaction(ctx, func(ctx context.Context, tx Tx) error { return tx.Replace(ctx, c, r, revision) })
	}
	if checkScope(r.Scope) != nil || r.ID == "" || revision <= 0 {
		return ErrInvalid
	}
	if err := checkReplaceRevision(r.Revision, revision); err != nil {
		return err
	}
	current, err := p.row(ctx, c, r.Scope, r.ID, true)
	if err != nil {
		return err
	}
	if !sameProvenance(current, r) || c == "sources" && current.TrustLevel != r.TrustLevel {
		return ErrConflict
	}
	if err := recordMemoryState(c, &current, &r, p.memoryObservation(c)); err != nil {
		return err
	}
	r.Keywords = DocumentKeywords(r.Text, r.Summary, r.Keywords)
	r.KeywordsLower = make([]string, len(r.Keywords))
	for i, k := range r.Keywords {
		r.KeywordsLower[i] = strings.ToLower(k)
	}
	stored, err := p.sealForWrite(ctx, c, r)
	if err != nil {
		return err
	}
	b, j, err := encodeRecord(stored)
	if err != nil {
		return ErrInvalid
	}
	vec, space, dim, err := pgVector(r.Embedding)
	if err != nil {
		return err
	}
	res, err := p.q().Exec(ctx, `UPDATE memory_records SET revision=$7,status=$8,kind=$9,updated_at=$10,run_at=$11,lease_until=$12,lease_token=$13,attempts=$14,payload=$15,doc=$16,embedding=$17::vector,embedding_space=$18,embedding_dimension=$19,search_tokens=$21::tsvector,search_context_indexed=true,search_tokens_version=2 WHERE collection=$1 AND id=$2 AND workspace_id=$3 AND project_id=$4 AND user_id=$5 AND agent_id=$6 AND revision=$20`, c, r.ID, r.Scope.WorkspaceID, r.Scope.ProjectID, r.Scope.UserID, r.Scope.AgentID, r.Revision, r.Status, r.Kind, r.UpdatedAt, r.RunAt, r.LeaseUntil, r.LeaseToken, r.Attempts, b, j, vec, space, dim, revision, pgSearchTokens(c, stored))
	if err != nil {
		return pgErr(err)
	}
	if res.RowsAffected() == 0 {
		return p.casMiss(ctx, c, r.Scope, r.ID)
	}
	return nativeInvalidateReplacedRecordTx(ctx, p, c, current, r)
}
func sameProvenance(a, b Record) bool {
	if !reflect.DeepEqual(a.ConversationOrder, b.ConversationOrder) {
		return false
	}
	if !reflect.DeepEqual(a.SkillBasis, b.SkillBasis) || a.SkillBasis != nil && a.SkillID != b.SkillID {
		return false
	}
	return (!derivedSkillKind(a.Kind) || a.Kind == b.Kind && reflect.DeepEqual(a.Relations, b.Relations)) && reflect.DeepEqual(a.ComparisonPlan, b.ComparisonPlan) && reflect.DeepEqual(a.ArchiveMessages, b.ArchiveMessages) && a.ErasureParentID == b.ErasureParentID && reflect.DeepEqual(a.Proposal, b.Proposal) && sameOrigin(a, b)
}

func sameOrigin(a, b Record) bool {
	return a.CreatedBy == b.CreatedBy && a.CreatedByType == b.CreatedByType && a.CreatedAt.Equal(b.CreatedAt) && reflect.DeepEqual(a.Sources, b.Sources) && reflect.DeepEqual(a.Generator, b.Generator) && a.OriginProduct == b.OriginProduct && a.SourceRef == b.SourceRef && effectiveSourceEventID(a) == effectiveSourceEventID(b) && a.TraceID == b.TraceID && reflect.DeepEqual(a.CollectedAt, b.CollectedAt)
}
func (p *Postgres) casMiss(ctx context.Context, c string, s Scope, id string) error {
	_, e := p.Get(ctx, c, s, id)
	if e == nil {
		return ErrConflict
	}
	return e
}
func (p *Postgres) Delete(ctx context.Context, c string, s Scope, id string, revision int64) error {
	if checkScope(s) != nil || id == "" || revision <= 0 {
		return ErrInvalid
	}
	res, e := p.q().Exec(ctx, `DELETE FROM memory_records WHERE collection=$1 AND id=$2 AND workspace_id=$3 AND project_id=$4 AND user_id=$5 AND agent_id=$6 AND revision=$7`, c, id, s.WorkspaceID, s.ProjectID, s.UserID, s.AgentID, revision)
	if e != nil {
		return pgErr(e)
	}
	if res.RowsAffected() == 0 {
		return p.casMiss(ctx, c, s, id)
	}
	return nil
}

// Serialization failures retry after a growing, jittered pause: retrying at once only meets the same
// concurrent transactions again (several quick approvals in the desktop failed all five attempts).
const txAttempts = 8

func txBackoff(ctx context.Context, attempt int) bool {
	base := time.Duration(10<<attempt) * time.Millisecond // 20ms … 1.28s
	var b [2]byte
	_, _ = rand.Read(b[:])
	t := time.NewTimer(base/2 + base*time.Duration(binary.LittleEndian.Uint16(b[:]))/65536)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (p *Postgres) Transaction(ctx context.Context, fn func(context.Context, Tx) error) error {
	return p.transactionWithIsolation(ctx, pgx.Serializable, fn)
}

// Archive mutations explicitly fence chunk and header revisions. ReadCommitted
// avoids retrying hundreds of megabytes when unrelated audit rows are inserted.
func (p *Postgres) SessionArchiveTransaction(ctx context.Context, fn func(context.Context, Tx) error) error {
	return p.transactionWithIsolation(ctx, pgx.ReadCommitted, fn)
}

// ReadTransaction runs a list read that share-locks the rows it returns and appends an audit row.
// The share locks already hold off writers until commit; serializable only added retry-exhausting
// conflicts between parallel reads and their audit inserts (#173).
func (p *Postgres) ReadTransaction(ctx context.Context, fn func(context.Context, Tx) error) error {
	return p.transactionWithIsolation(ctx, pgx.ReadCommitted, fn)
}

func (p *Postgres) transactionWithIsolation(ctx context.Context, isolation pgx.TxIsoLevel, fn func(context.Context, Tx) error) error {
	if fn == nil {
		return ErrInvalid
	}
	if p.tx != nil {
		return fn(ctx, p)
	}
	return p.runTransaction(ctx, isolation, nil, "", fn)
}

// runTransaction takes a LOCK TABLE statement in lock before the transaction's snapshot, which then holds every row committed until the lock was granted.
func (p *Postgres) runTransaction(ctx context.Context, isolation pgx.TxIsoLevel, gate *publicationGate, lock string, fn func(context.Context, Tx) error) error {
	for i := 0; i < txAttempts; i++ {
		if i > 0 && !txBackoff(ctx, i) {
			return ErrUnavailable
		}
		var scope *Scope
		if gate != nil && (i > 0 || gate.configured) {
			scope = &gate.scope
		}
		err := p.transactionAttempt(ctx, isolation, scope, lock, fn)
		var transient transientTransactionError
		if !errors.As(err, &transient) {
			return err
		}
	}
	slog.Warn("PostgreSQL transaction retry budget exhausted", "attempts", txAttempts, "isolation", string(isolation))
	return ErrUnavailable
}

func (p *Postgres) transactionAttempt(ctx context.Context, isolation pgx.TxIsoLevel, gate *Scope, lock string, fn func(context.Context, Tx) error) error {
	begin := p.pool.BeginTx
	if gate != nil {
		conn, release, err := p.lockSearchPublication(ctx, *gate)
		if err != nil {
			return err
		}
		defer release()
		begin = conn.BeginTx
	}
	tx, e := begin(ctx, pgx.TxOptions{IsoLevel: isolation})
	if e != nil {
		return ErrUnavailable
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if lock != "" {
		if _, e = tx.Exec(ctx, lock); e != nil {
			return pgErr(e)
		}
	}
	if _, e = tx.Exec(ctx, `SELECT arkism.check_maintenance_access()`); e != nil {
		return pgErr(e)
	}
	tokenHash, bound := p.effectiveTokenHash(ctx)
	if bound {
		if _, e = tx.Exec(ctx, `SELECT set_config('arkism.token_hash',$1,true)`, tokenHash); e != nil {
			return pgErr(e)
		}
	}
	// A pushed offline mutation names its client node on the memories and skills it writes.
	if node := syncOriginNode(ctx); node != "" {
		if _, e = tx.Exec(ctx, `SELECT set_config('arkism.origin_node',$1,true)`, node); e != nil {
			return pgErr(e)
		}
	}
	child := &Postgres{pool: p.pool, tx: tx, erasureOnly: p.erasureOnly, tokenHash: tokenHash, vectorMaxDistance: p.vectorMaxDistance, vectorIndexMinScope: p.vectorIndexMinScope, spaceKeys: p.spaceKeys, spaceGuard: p.spaceGuard}
	if e = fn(ctx, child); e != nil {
		return e
	}
	return pgErr(tx.Commit(ctx))
}

func (p *Postgres) SourceMetadata(ctx context.Context, s Scope, ids []string, includeText bool) ([]Record, error) {
	if checkScope(s) != nil || len(ids) == 0 || len(ids) > 64 {
		return nil, ErrInvalid
	}
	payloads, e := p.sourcePayloads(ctx, s, ids)
	if e != nil {
		return nil, e
	}
	var out []Record
	for _, b := range payloads {
		r, e := p.decode(ctx, b)
		if e != nil {
			return nil, e
		}
		if !includeText {
			r.Text = ""
			r.SkillBundle = nil
		}
		out = append(out, r)
	}
	return out, nil
}

func (p *Postgres) sourcePayloads(ctx context.Context, s Scope, ids []string) ([][]byte, error) {
	if ahead, ok := p.page.all("sources", s, ids); ok {
		return ahead, nil
	}
	rows, e := p.q().Query(ctx, `SELECT payload FROM memory_records WHERE collection='sources' AND workspace_id=$1 AND project_id=$2 AND user_id=$3 AND agent_id=$4 AND id=ANY($5)`, s.WorkspaceID, s.ProjectID, s.UserID, s.AgentID, ids)
	if e != nil {
		return nil, pgErr(e)
	}
	out, e := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	return out, pgErr(e)
}

func (p *Postgres) fence(ctx context.Context, s Scope, c, id string, rev int64, mode string) error {
	if p.tx == nil {
		return p.Transaction(ctx, func(ctx context.Context, tx Tx) error { return tx.(*Postgres).fence(ctx, s, c, id, rev, mode) })
	}
	if checkScope(s) != nil || id == "" || rev < 1 {
		return ErrInvalid
	}
	r, e := p.row(ctx, c, s, id, true)
	if e != nil {
		return mapFence(e)
	}
	if e = checkFenceMode(r, c, rev, mode); e != nil {
		return e
	}
	r.MemoryReferenceFence++
	if mode == "run" {
		r.RunCallFence++
	}
	return p.writePayload(ctx, c, r, true)
}

func checkFenceMode(r Record, c string, rev int64, mode string) error {
	if mode == "search" && (r.Status != "active" || !live(r)) {
		return ErrConflict
	}
	if mode == "source" && (r.PrivacyQuarantined || r.Status != "active" || (r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now()))) {
		return ErrConflict
	}
	if mode == "revision" && r.Revision != rev {
		return ErrConflict
	}
	if mode == "search" && r.Revision != rev {
		return ErrConflict
	}
	if mode == "run" && r.Revision != rev {
		return ErrConflict
	}
	if mode == "relation" && c != "memories" && c != "memory_candidates" {
		return ErrInvalid
	}
	return nil
}
func mapFence(e error) error {
	if errors.Is(e, ErrNotFound) {
		return ErrConflict
	}
	return e
}
func (p *Postgres) writePayload(ctx context.Context, c string, r Record, fenceOnly bool) error {
	// Fence/lease updates must retain fields not modeled by this binary.
	var original []byte
	e := p.q().QueryRow(ctx, `SELECT payload FROM memory_records WHERE collection=$1 AND id=$2 AND workspace_id=$3 AND project_id=$4 AND user_id=$5 AND agent_id=$6 FOR UPDATE`, c, r.ID, r.Scope.WorkspaceID, r.Scope.ProjectID, r.Scope.UserID, r.Scope.AgentID).Scan(&original)
	if e != nil {
		return pgErr(e)
	}
	var fields map[string]json.RawMessage
	if e = json.Unmarshal(original, &fields); e != nil {
		return ErrUnavailable
	}
	updated, _, e := encodeRecord(r)
	if e != nil {
		return ErrInvalid
	}
	var values map[string]json.RawMessage
	if e = json.Unmarshal(updated, &values); e != nil {
		return ErrInvalid
	}
	keys := []string{"memory_reference_fence", "run_call_fence"}
	if !fenceOnly {
		keys = append(keys, "revision", "status", "kind", "updated_at", "lease_until", "lease_token", "attempts", "run_at", "job_error")
	}
	for _, key := range keys {
		if value, ok := values[key]; ok {
			fields[key] = value
		} else {
			delete(fields, key)
		}
	}
	b, e := json.Marshal(fields)
	if e != nil {
		return ErrInvalid
	}
	j := json.RawMessage(b)
	var res pgconn.CommandTag
	if fenceOnly {
		// A logical read writes its counters to serialize with mutations, but
		// must preserve indexed state. Decoded storage dates have millisecond
		// precision; copying them into SQL would change microsecond sort/lease
		// boundaries even though the record's logical revision is unchanged.
		res, e = p.q().Exec(ctx, `UPDATE memory_records SET payload=$1,doc=$2 WHERE collection=$3 AND id=$4 AND workspace_id=$5 AND project_id=$6 AND user_id=$7 AND agent_id=$8 AND revision=$9`, b, j, c, r.ID, r.Scope.WorkspaceID, r.Scope.ProjectID, r.Scope.UserID, r.Scope.AgentID, r.Revision)
	} else {
		res, e = p.q().Exec(ctx, `UPDATE memory_records SET revision=$9,status=$11,kind=$12,updated_at=$13,lease_until=$14,lease_token=$15,attempts=$16,run_at=$17,payload=$1,doc=$2 WHERE collection=$3 AND id=$4 AND workspace_id=$5 AND project_id=$6 AND user_id=$7 AND agent_id=$8 AND revision IN ($9,$10)`, b, j, c, r.ID, r.Scope.WorkspaceID, r.Scope.ProjectID, r.Scope.UserID, r.Scope.AgentID, r.Revision, r.Revision-1, r.Status, r.Kind, r.UpdatedAt, r.LeaseUntil, r.LeaseToken, r.Attempts, r.RunAt)
	}
	if e != nil {
		return pgErr(e)
	}
	if res.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// LockForRead share-locks rows a read is about to return, in one statement. It blocks concurrent
// writers until the read commits and returns each row's latest version, so the caller's comparison
// with what it listed fails with a conflict when a row changed, which is what per-row fence writes
// gave list reads, without rewriting each row and its search indexes.
func (p *Postgres) LockForRead(ctx context.Context, s Scope, collection string, ids []string) (map[string]Record, error) {
	if p.tx == nil || checkScope(s) != nil || !knownCollection(collection) || len(ids) == 0 || len(ids) > 500 {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT payload FROM memory_records WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=$5 AND id=ANY($6) ORDER BY id FOR SHARE`, collection, s.WorkspaceID, s.ProjectID, s.UserID, s.AgentID, ids)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := map[string]Record{}
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return nil, pgErr(err)
		}
		r, e := p.decode(ctx, b)
		if e != nil {
			return nil, e
		}
		if !sameScope(r.Scope, s) {
			return nil, ErrConflict
		}
		out[r.ID] = r
	}
	if err = rows.Err(); err != nil {
		return nil, pgErr(err)
	}
	return out, nil
}

func (p *Postgres) FenceSource(ctx context.Context, s Scope, id string) error {
	return p.fence(ctx, s, "sources", id, 1, "source")
}
func (p *Postgres) FenceRelationMember(ctx context.Context, s Scope, c, id string) error {
	return p.fence(ctx, s, c, id, 1, "relation")
}
func (p *Postgres) FenceSearchRead(ctx context.Context, s Scope, c, id string, rev int64) error {
	if !knownCollection(c) || c == "jobs" || c == "audit_events" || !validRunLabel(id, 256) {
		return ErrInvalid
	}
	return p.fence(ctx, s, c, id, rev, "search")
}

// FenceRunCall: a real parent write serializes call insertion against run
// completion even when the caller's logical revision is unchanged. Use only
// inside a transaction.
// shortcut: one run is a write hotspot; measure retries before adding coordination.
func (p *Postgres) FenceRunCall(ctx context.Context, s Scope, id string, rev int64) error {
	return p.fence(ctx, s, "agent_runs", id, rev, "run")
}
func (p *Postgres) CheckRunToolTimes(ctx context.Context, s Scope, id string, finished time.Time) error {
	if checkScope(s) != nil || id == "" || finished.IsZero() {
		return ErrInvalid
	}
	rows, e := p.q().Query(ctx, `SELECT payload FROM memory_records WHERE collection='tool_calls' AND workspace_id=$1 AND project_id=$2 AND user_id=$3 AND agent_id=$4 AND doc->'target'->>'collection'='agent_runs' AND doc->'target'->>'id'=$5`, s.WorkspaceID, s.ProjectID, s.UserID, s.AgentID, id)
	if e != nil {
		return pgErr(e)
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return ErrUnavailable
		}
		r, e := pgDecode(b)
		if e != nil {
			return e
		}
		if r.Target != nil && r.Target.Collection == "agent_runs" && r.Target.ID == id && (r.ToolCall == nil || r.ToolCall.FinishedAt.IsZero() || r.ToolCall.FinishedAt.After(finished)) {
			return ErrConflict
		}
	}
	return rows.Err()
}

// ClaimJob leases the next job of the worker's rounds. Webhook deliveries wait for
// other servers, so they have a claim and loops of their own (webhook_send.go).
func (p *Postgres) ClaimJob(ctx context.Context, now time.Time, lease time.Duration) (Record, error) {
	kinds := append([]string{"embedding", autoDeriveJobKind, deriveScheduleKind, captureMergeGateKind, approvedEntitiesJobKind, dreamJobKind, localPreviewKind, skillCanaryEvalKind}, erasureJobKinds...)
	if p.erasureOnly {
		kinds = erasureJobKinds
	}
	return p.claimJob(ctx, now, lease, claimJobSelectSQL(len(kinds)), kinds, now.UTC())
}

// claimJob leases the one job that query, a claimJobSelectSQL, finds.
func (p *Postgres) claimJob(ctx context.Context, now time.Time, lease time.Duration, query string, args ...any) (Record, error) {
	if lease <= 0 {
		return Record{}, ErrInvalid
	}
	var out Record
	quarantined := false
	// A claim changes one locked row, so serializable predicate conflicts add
	// retries without strengthening the lease fence. Existing caller-owned
	// transactions retain their isolation through transactionWithIsolation.
	e := p.transactionWithIsolation(ctx, pgx.ReadCommitted, func(ctx context.Context, tx Tx) (claimErr error) {
		quarantined = false
		pp := tx.(*Postgres)
		restorePlan, err := pp.preferOrderedJobClaim(ctx)
		if err != nil {
			return err
		}
		defer func() {
			if err := restorePlan(); claimErr == nil {
				claimErr = err
			}
		}()
		// An unnamed execution plans under this claim's local preference even if
		// the connection already cached a different generic plan for this SQL.
		rows, e := pp.q().Query(ctx, query, append([]any{pgx.QueryExecModeExec}, args...)...)
		if e != nil {
			return pgErr(e)
		}
		if !rows.Next() {
			// pgx reports server errors (serialization, timeout) only here.
			rows.Close()
			if e = rows.Err(); e != nil {
				return pgErr(e)
			}
			return ErrNotFound
		}
		var b []byte
		var id string
		var scope Scope
		var revision int64
		var kind, status string
		var attempts int
		var currentRunAt, snapshotRunAt *time.Time
		if e = rows.Scan(&id, &scope.WorkspaceID, &scope.ProjectID, &scope.UserID, &scope.AgentID, &revision, &kind, &status, &attempts, &b, &currentRunAt, &snapshotRunAt); e != nil {
			rows.Close()
			return ErrUnavailable
		}
		rows.Close()
		if e = restorePlan(); e != nil {
			return e
		}
		if e = checkJobClaimPriority(currentRunAt, snapshotRunAt); e != nil {
			return e
		}
		out, e = pgDecode(b)
		if e != nil || out.ID != id || out.Scope != scope || out.Revision != revision || out.Kind != kind || out.Status != status || out.Attempts != attempts {
			// Quarantine in the same committed transaction, preserving the exact
			// original payload/doc for administrator repair. Column status is the
			// queue's authority; a corrupt payload must not starve later jobs.
			_, err := pp.q().Exec(ctx, `UPDATE memory_records SET status='failed',attempts=attempts+1,revision=revision+1,updated_at=$6,lease_token='',lease_until=NULL WHERE collection='jobs' AND id=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=$5`, id, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, now.UTC())
			quarantined = err == nil
			return pgErr(err)
		}
		tok, e := newLeaseToken()
		if e != nil {
			return ErrUnavailable
		}
		out.Status = JobStatusRunning
		out.LeaseUntil = now.UTC().Add(lease)
		out.LeaseToken = tok
		out.UpdatedAt = now.UTC()
		out.Attempts++
		out.Revision++
		return pp.writePayload(ctx, "jobs", out, false)
	})
	if e == nil && quarantined {
		return Record{}, ErrUnavailable
	}
	return out, e
}
func (p *Postgres) FinishJob(ctx context.Context, r Record, success bool) error {
	if checkScope(r.Scope) != nil || r.ID == "" || r.LeaseToken == "" || r.Revision <= 0 {
		return ErrInvalid
	}
	return p.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		pp := tx.(*Postgres)
		cur, e := pp.row(ctx, "jobs", r.Scope, r.ID, true)
		if e != nil {
			return e
		}
		if cur.Revision != r.Revision || cur.LeaseToken != r.LeaseToken {
			return ErrConflict
		}
		now := time.Now().UTC()
		cur.LeaseToken = ""
		cur.LeaseUntil = time.Time{}
		cur.UpdatedAt = now
		cur.JobError = r.JobError
		cur.Revision++
		if success {
			cur.Status = JobStatusDone
		} else if r.Attempts >= maxJobAttempts {
			cur.Status = JobStatusFailed
		} else {
			cur.Status = JobStatusRetry
			x := now.Add(retryDelay(r.Attempts))
			cur.RunAt = &x
		}
		if e = pp.writePayload(ctx, "jobs", cur, false); e != nil {
			return e
		}

		return nil
	})
}

// PoolStats reports the connection pool; a transaction-bound handle has none.
func (p *Postgres) PoolStats() (PoolStats, bool) {
	if p == nil || p.pool == nil || p.tx != nil {
		return PoolStats{}, false
	}
	st := p.pool.Stat()
	return PoolStats{Acquired: int64(st.AcquiredConns()), Idle: int64(st.IdleConns()), Total: int64(st.TotalConns()), Max: int64(st.MaxConns()),
		Acquires: st.AcquireCount(), EmptyAcquires: st.EmptyAcquireCount(), Cancel: st.CanceledAcquireCount(), AcquireSeconds: st.AcquireDuration().Seconds()}, true
}
