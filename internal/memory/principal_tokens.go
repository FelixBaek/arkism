package memory

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const MaxPrincipalTokenTTL = 90 * 24 * time.Hour

// NewPrincipalToken generates 256 random bits, encoded without padding. Token
// validation can reject obvious weak inputs; it cannot prove how a caller
// generated a supplied secret. Use this generator rather than a password.
func NewPrincipalToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", ErrUnavailable
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	if !ValidPrincipalToken(token) {
		return "", ErrUnavailable
	}
	return token, nil
}

// ValidPrincipalToken accepts 32-byte secrets in canonical base64url or hex.
// Repeated-byte and short-alphabet inputs are rejected as obvious weak tokens.
func ValidPrincipalToken(token string) bool {
	var raw []byte
	var err error
	switch len(token) {
	case 43:
		raw, err = base64.RawURLEncoding.Strict().DecodeString(token)
		if err == nil && base64.RawURLEncoding.EncodeToString(raw) != token {
			return false
		}
	case 64:
		raw, err = hex.DecodeString(token)
	default:
		return false
	}
	if err != nil || len(raw) != 32 {
		return false
	}
	seen := map[byte]bool{}
	for _, b := range raw {
		seen[b] = true
	}
	return len(seen) >= 16
}

// What a principal command refuses, in fixed words that memory-principal may print.
var (
	errNoPrincipal     = &StoreProblem{"no principal has this ID", ErrNotFound}
	errPrincipalToken  = &StoreProblem{"this principal has another token; give its current one, or replace it with --rotate-token (--reset-token when it is lost)", ErrConflict}
	errPreviousToken   = &StoreProblem{"the previous token is not the current token of this principal; use --reset-token if that one is lost", ErrConflict}
	errTokenNotCurrent = &StoreProblem{"this is not the current token of a principal with this ID: it was replaced or belongs to another; --reset-token makes a new one", ErrDenied}
	errTokenUsed       = &StoreProblem{"this token has been used before; generate a new one", ErrConflict}
	errRevoked         = &StoreProblem{"this principal is revoked and a rotation does not bring it back; --reset-token does", ErrDenied}
	errWorkerToken     = &StoreProblem{"MEMORY_WORKER_TOKEN is not accepted: the token expired (it lasts at most 90 days), was replaced or revoked, or was not copied whole; set the current one, or make a new one (guide/principal-tokens.md)", ErrDenied}
	errTokenElsewhere  = &StoreProblem{"this principal belongs to a connected assistant or an API key; make a new connection or key in the app instead", ErrDenied}
)

// CheckPrincipalAdmin says why this connection cannot manage principals: any role but the schema owner
// sees none of them, and a new database does not have the tables yet.
func (p *Postgres) CheckPrincipalAdmin(ctx context.Context) error {
	if err := requireOwnerConnection(ctx, p.pool); err != nil {
		return err
	}
	var ready bool
	if err := p.pool.QueryRow(ctx, `SELECT to_regclass('arkism.principal_token_history') IS NOT NULL`).Scan(&ready); err != nil {
		return pgErr(err)
	}
	if !ready {
		return schemaFailure("is missing or too old; run memoryd --init-db with this connection first")
	}
	return nil
}

// knownToken reports whether an active principal holds token now, whatever that one may do.
func (p *Postgres) knownToken(ctx context.Context, token string) (bool, error) {
	var known bool
	err := p.q().QueryRow(ContextWithPostgresToken(ctx, token), `SELECT EXISTS(SELECT 1 FROM current_principal())`).Scan(&known)
	return known, pgErr(err)
}

// CheckWorkerToken is ErrDenied when no active principal has the server's own token now.
func (p *Postgres) CheckWorkerToken(ctx context.Context, token string) error {
	known, err := p.knownToken(ctx, token)
	if err == nil && !known {
		return errWorkerToken
	}
	return err
}

func principalTokenTTL(ttl time.Duration) (time.Duration, error) {
	if ttl == 0 {
		ttl = MaxPrincipalTokenTTL
	}
	if ttl < time.Minute || ttl > MaxPrincipalTokenTTL {
		return 0, ErrInvalid
	}
	return ttl, nil
}

func lockPrincipal(ctx context.Context, q pgQuery, id string) error {
	_, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('arkism.principal:' || $1,0))`, id)
	return err
}

func insertPrincipalToken(ctx context.Context, q pgQuery, id string, digest, previous []byte, ttl time.Duration) error {
	_, err := q.Exec(ctx, `INSERT INTO principal_token_history(token_sha256,principal_id,issued_at,expires_at,rotated_from)
VALUES($1,$2,statement_timestamp(),statement_timestamp()+$3::double precision*interval '1 second',$4)`, digest, id, ttl.Seconds(), previous)
	return tokenStoreErr(err)
}

// tokenStoreErr is pgErr for a statement that stores a digest: a duplicate is a token someone used before.
func tokenStoreErr(err error) error {
	if err = pgErr(err); errors.Is(err, errDuplicateID) {
		return errTokenUsed
	}
	return err
}

// provisionPrincipalToken never silently rotates or extends an existing token.
// Updating a project's grants cannot prolong an expired credential.
func provisionPrincipalToken(ctx context.Context, q pgQuery, grant PrincipalGrant, digest []byte, ttl time.Duration) error {
	if err := lockPrincipal(ctx, q, grant.PrincipalID); err != nil {
		return err
	}
	var old []byte
	err := q.QueryRow(ctx, `SELECT token_sha256 FROM principals WHERE id=$1 FOR UPDATE`, grant.PrincipalID).Scan(&old)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		if !bytes.Equal(old, digest) {
			return errPrincipalToken
		}
		_, err = q.Exec(ctx, `UPDATE principals SET role=$2,active=true WHERE id=$1`, grant.PrincipalID, grant.Role)
		return pgErr(err)
	}
	if _, err = q.Exec(ctx, `INSERT INTO principals(id,role,token_sha256,active) VALUES($1,$2,$3,true)`, grant.PrincipalID, grant.Role, digest); err != nil {
		return tokenStoreErr(err)
	}
	return insertPrincipalToken(ctx, q, grant.PrincipalID, digest, nil, ttl)
}

type PrincipalTokenRotation struct {
	PrincipalID   string
	PreviousToken string
	Token         string
	TTL           time.Duration
}

// RotatePrincipalToken is an offline init-role operation. It atomically changes
// the current digest and records its predecessor; grants and role are retained.
// A previous token may be expired, but cannot belong to a revoked principal.
func (p *Postgres) RotatePrincipalToken(ctx context.Context, in PrincipalTokenRotation) error {
	if err := checkPrincipalID(in.PrincipalID); err != nil {
		return err
	}
	ttl, err := principalTokenTTL(in.TTL)
	if err != nil || !ValidPrincipalToken(in.Token) || in.PreviousToken == "" || len(in.PreviousToken) > 4096 || in.Token == in.PreviousToken {
		return ErrInvalid
	}
	old := sha256.Sum256([]byte(in.PreviousToken))
	next := sha256.Sum256([]byte(in.Token))
	return p.replacePrincipalToken(ctx, in.PrincipalID, func(q pgQuery, digest []byte, active bool) error {
		if !active {
			return errRevoked
		}
		if bytes.Equal(digest, next[:]) {
			// Resume after a client saved its pending token and the database
			// committed, but the client crashed before recording completion.
			var replay bool
			err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM principal_token_history WHERE token_sha256=$1 AND principal_id=$2 AND rotated_from=$3)`, next[:], in.PrincipalID, old[:]).Scan(&replay)
			if err != nil {
				return pgErr(err)
			}
			if replay {
				return nil
			}
			return errPreviousToken
		}
		if !bytes.Equal(digest, old[:]) {
			return errPreviousToken
		}
		if err := insertPrincipalToken(ctx, q, in.PrincipalID, next[:], old[:], ttl); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `UPDATE principals SET token_sha256=$2 WHERE id=$1`, in.PrincipalID, next[:])
		return pgErr(err)
	})
}

// replacePrincipalToken runs change on one locked principal, with its current digest.
func (p *Postgres) replacePrincipalToken(ctx context.Context, id string, change func(q pgQuery, digest []byte, active bool) error) error {
	return p.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		q := tx.(*Postgres).q()
		if err := lockPrincipal(ctx, q, id); err != nil {
			return err
		}
		var digest []byte
		var active bool
		err := q.QueryRow(ctx, `SELECT token_sha256,active FROM principals WHERE id=$1 FOR UPDATE`, id).Scan(&digest, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoPrincipal
		}
		if err != nil {
			return pgErr(err)
		}
		return change(q, digest, active)
	})
}

// ResetPrincipalToken gives a principal whose token is lost a new one, without the old one, and lets a
// revoked principal in again. It keeps the role and the grants. Repeating it with the same token changes
// nothing and does not extend that token. The tokens of connected assistants and API keys are kept in
// records of their own, so those are refused.
func (p *Postgres) ResetPrincipalToken(ctx context.Context, id, token string, ttl time.Duration) error {
	if err := checkPrincipalID(id); err != nil {
		return err
	}
	ttl, err := principalTokenTTL(ttl)
	if err != nil || !ValidPrincipalToken(token) {
		return ErrInvalid
	}
	if strings.HasPrefix(id, "oauth:") || strings.HasPrefix(id, "app:") {
		return errTokenElsewhere
	}
	next := sha256.Sum256([]byte(token))
	return p.replacePrincipalToken(ctx, id, func(q pgQuery, digest []byte, _ bool) error {
		if !bytes.Equal(digest, next[:]) {
			if err := insertPrincipalToken(ctx, q, id, next[:], digest, ttl); err != nil {
				return err
			}
		}
		_, err := q.Exec(ctx, `UPDATE principals SET token_sha256=$2,active=true WHERE id=$1`, id, next[:])
		return pgErr(err)
	})
}

type PrincipalTokenStatus struct {
	PrincipalID   string     `json:"principal_id"`
	IssuedAt      *time.Time `json:"issued_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	Active        bool       `json:"active"`
	RotateBefore  time.Time  `json:"rotate_before"`
	NeedsRotation bool       `json:"needs_rotation"`
	DaysLeft      int        `json:"days_left"` // whole days until ExpiresAt; negative once expired
}

// PrincipalTokenStatus requires the init connection and the current secret. It
// exposes lifecycle metadata, never a digest or raw token. Legacy credentials
// request rotation immediately; newly issued ones have a 30-day renewal margin.
func (p *Postgres) PrincipalTokenStatus(ctx context.Context, id, token string) (PrincipalTokenStatus, error) {
	out := PrincipalTokenStatus{PrincipalID: id}
	if err := checkPrincipalID(id); err != nil {
		return out, err
	}
	if token == "" || len(token) > 4096 {
		return out, ErrInvalid
	}
	digest := sha256.Sum256([]byte(token))
	err := p.q().QueryRow(ctx, `SELECT t.issued_at,t.expires_at,p.active,t.expires_at-interval '720 hours',
t.issued_at IS NULL OR t.expires_at<=statement_timestamp()+interval '720 hours'
FROM principals p JOIN principal_token_history t ON t.token_sha256=p.token_sha256 AND t.principal_id=p.id
WHERE p.id=$1 AND p.token_sha256=$2`, id, digest[:]).Scan(&out.IssuedAt, &out.ExpiresAt, &out.Active, &out.RotateBefore, &out.NeedsRotation)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, errTokenNotCurrent
	}
	out.DaysLeft = int(math.Floor(time.Until(out.ExpiresAt).Hours() / 24))
	return out, pgErr(err)
}
