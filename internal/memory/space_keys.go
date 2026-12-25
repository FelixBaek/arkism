package memory

import (
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
)

// Space encryption keys (envelope encryption).
//
// A space a person turns encryption on for gets one random 32-byte data key (DEK). The DEK is
// kept only wrapped: AES-256-GCM under a key-encryption key (KEK) the server holds in memory,
// with the key id as associated data, in the namespace_keys table (migration 0016). The KEK
// comes from MEMORY_KEK (base64, 32 bytes). When that is unset it is derived with HKDF-SHA256
// from MEMORY_SESSION_ARCHIVE_KEY under its own label, so the desktop app and the Docker image,
// which already generate that key, need no new secret. Setting MEMORY_KEK later keeps the derived
// KEK as a previous key, so rows wrapped under it still open; memoryd -rewrap-keys then moves
// every row to the current KEK. MEMORY_KEK_PREVIOUS (base64) names one more previous KEK for a
// rotation from one MEMORY_KEK to another.
//
// A KEK is named by kek_id, a fingerprint (HMAC-free SHA-256 under a label, 8 bytes), never by
// the key. Losing every KEK a row was wrapped under loses that space's sealed text for good.

const (
	spaceKEKInfo      = "arkism/space-kek/v1"
	spaceKEKIDLabel   = "arkism/kek-id/v1\x00"
	spaceKeyWrapLabel = "arkism/namespace-key/v1\x00"
	spaceKeySize      = 32
)

// errSpaceKey: a wrapped key or a sealed body that does not open under the keys held.
var errSpaceKey = fmt.Errorf("space_key: %w", ErrUnavailable)

// SpaceKeys holds the KEKs this process can unwrap with (the current one wraps new keys) and
// a cache of unwrapped data keys by key id. The cache never widens access: a sealed row is
// only read after row-level security let the caller read that row.
type SpaceKeys struct {
	current string
	keks    map[string][]byte
	mu      sync.Mutex
	deks    map[string][]byte
}

// NewSpaceKeys takes the current KEK and any previous ones; each must be 32 bytes.
func NewSpaceKeys(current []byte, previous ...[]byte) (*SpaceKeys, error) {
	if len(current) != spaceKeySize {
		return nil, ErrInvalid
	}
	k := &SpaceKeys{current: spaceKEKID(current), keks: map[string][]byte{}, deks: map[string][]byte{}}
	for _, key := range append([][]byte{current}, previous...) {
		if len(key) != spaceKeySize {
			return nil, ErrInvalid
		}
		if _, ok := k.keks[spaceKEKID(key)]; !ok {
			k.keks[spaceKEKID(key)] = append([]byte(nil), key...)
		}
	}
	return k, nil
}

// CurrentKEKID is the fingerprint of the KEK new keys are wrapped under.
func (k *SpaceKeys) CurrentKEKID() string { return k.current }

// DeriveSpaceKEK derives the KEK from the session-archive key under its own label.
func DeriveSpaceKEK(archiveKey []byte) ([]byte, error) {
	if len(archiveKey) != spaceKeySize {
		return nil, ErrInvalid
	}
	return hkdf.Key(sha256.New, archiveKey, nil, spaceKEKInfo, spaceKeySize)
}

// ParseSpaceKEK reads a base64 32-byte KEK (standard or URL alphabet, padding optional).
func ParseSpaceKEK(raw string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := enc.DecodeString(raw); err == nil && len(key) == spaceKeySize {
			return key, nil
		}
	}
	return nil, ErrInvalid
}

func spaceKEKID(kek []byte) string {
	sum := sha256.Sum256(append([]byte(spaceKEKIDLabel), kek...))
	return hex.EncodeToString(sum[:8])
}

func spaceKeyWrapAAD(keyID string) []byte { return []byte(spaceKeyWrapLabel + keyID) }

// newSpaceKey makes a fresh key id and data key and wraps the key under the current KEK.
func (k *SpaceKeys) newSpaceKey() (keyID, wrapped string, err error) {
	if k == nil {
		return "", "", errSpaceKey
	}
	var id [16]byte
	dek := make([]byte, spaceKeySize)
	if _, err = rand.Read(id[:]); err != nil {
		return "", "", ErrUnavailable
	}
	if _, err = rand.Read(dek); err != nil {
		return "", "", ErrUnavailable
	}
	keyID = hex.EncodeToString(id[:])
	if wrapped, err = sealAEAD(k.keks[k.current], dek, spaceKeyWrapAAD(keyID)); err != nil {
		return "", "", err
	}
	k.remember(keyID, dek)
	return keyID, wrapped, nil
}

// unwrap opens a wrapped data key with the KEK its row names.
func (k *SpaceKeys) unwrap(keyID, kekID, wrapped string) ([]byte, error) {
	if k == nil {
		return nil, errSpaceKey
	}
	kek, ok := k.keks[kekID]
	if !ok {
		return nil, errSpaceKey
	}
	dek, err := openAEAD(kek, wrapped, spaceKeyWrapAAD(keyID), errSpaceKey)
	if err != nil || len(dek) != spaceKeySize {
		return nil, errSpaceKey
	}
	return dek, nil
}

// rewrap moves a wrapped key to the current KEK; done reports a row already under it.
func (k *SpaceKeys) rewrap(keyID, kekID, wrapped string) (string, bool, error) {
	if kekID == k.current {
		return wrapped, true, nil
	}
	dek, err := k.unwrap(keyID, kekID, wrapped)
	if err != nil {
		return "", false, err
	}
	out, err := sealAEAD(k.keks[k.current], dek, spaceKeyWrapAAD(keyID))
	return out, false, err
}

func (k *SpaceKeys) cached(keyID string) []byte {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.deks[keyID]
}

func (k *SpaceKeys) remember(keyID string, dek []byte) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.deks[keyID] = dek
}

// SetSpaceKeys gives the store the KEKs that open encrypted spaces. Nil leaves encrypted
// spaces unreadable and unwritable (their sealed text stays sealed) and refuses turning one on.
func (p *Postgres) SetSpaceKeys(k *SpaceKeys) { p.spaceKeys = k }

// spaceKeyRow is one namespace_keys row as the store reads it.
type spaceKeyRow struct{ keyID, kekID, wrapped string }

// spaceWriteKey returns the key id and data key of an encrypted space, or "" for a plain one.
// A space that is encrypted while this process holds no KEK that opens its key is unavailable:
// a write never falls back to plaintext.
func (p *Postgres) spaceWriteKey(ctx context.Context, s Scope) (string, []byte, error) {
	var row spaceKeyRow
	err := p.q().QueryRow(ctx, `SELECT key_id,kek_id,wrapped_dek FROM namespace_keys WHERE workspace_id=$1 AND project_id=$2`,
		s.WorkspaceID, s.ProjectID).Scan(&row.keyID, &row.kekID, &row.wrapped)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, pgErr(err)
	}
	dek, err := p.spaceDEK(row)
	return row.keyID, dek, err
}

// spaceReadKey returns the data key a sealed record names. The namespace_keys read runs under
// the caller's row-level security, so a principal that may not read the space gets no key.
func (p *Postgres) spaceReadKey(ctx context.Context, keyID string) ([]byte, error) {
	if dek := p.spaceKeys.cachedKey(keyID); dek != nil {
		return dek, nil
	}
	row := spaceKeyRow{keyID: keyID}
	err := p.q().QueryRow(ctx, `SELECT kek_id,wrapped_dek FROM namespace_keys WHERE key_id=$1`, keyID).Scan(&row.kekID, &row.wrapped)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errSpaceKey
	}
	if err != nil {
		return nil, pgErr(err)
	}
	return p.spaceDEK(row)
}

func (k *SpaceKeys) cachedKey(keyID string) []byte {
	if k == nil {
		return nil
	}
	return k.cached(keyID)
}

func (p *Postgres) spaceDEK(row spaceKeyRow) ([]byte, error) {
	if dek := p.spaceKeys.cachedKey(row.keyID); dek != nil {
		return dek, nil
	}
	dek, err := p.spaceKeys.unwrap(row.keyID, row.kekID, row.wrapped)
	if err != nil {
		return nil, err
	}
	p.spaceKeys.remember(row.keyID, dek)
	return dek, nil
}

// spaceEncryptedCollections are the collections whose body text is sealed in an encrypted
// space: memories, their candidates, the sources they cite, observations and reflections made
// from them, and work checkpoints (handoff packets among them).
var spaceEncryptedCollections = []string{colMemories, "memory_candidates", "sources", colObservations, colReflections, colWorkCheckpoints}

// SpaceEncrypted reports whether the space has a data key.
func (p *Postgres) SpaceEncrypted(ctx context.Context, s Scope) (bool, error) {
	var on bool
	err := p.q().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM namespace_keys WHERE workspace_id=$1 AND project_id=$2)`, s.WorkspaceID, s.ProjectID).Scan(&on)
	return on, pgErr(err)
}

// EnableSpaceEncryption creates the space's data key inside the caller's transaction. It
// refuses a space that already holds rows of those collections: they
// would stay plaintext, so a person turns encryption on for a new space (v1). A space that
// already has a key is left as it is.
func (p *Postgres) EnableSpaceEncryption(ctx context.Context, s Scope) error {
	if p.spaceKeys == nil {
		return reasonError{ErrUnavailable, "encryption: the server holds no key-encryption key (set MEMORY_KEK or MEMORY_SESSION_ARCHIVE_KEY)"}
	}
	if on, err := p.SpaceEncrypted(ctx, s); err != nil || on {
		return err
	}
	var used bool
	err := p.q().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM memory_records WHERE workspace_id=$1 AND project_id=$2 AND collection=ANY($3))`,
		s.WorkspaceID, s.ProjectID, spaceEncryptedCollections).Scan(&used)
	if err != nil {
		return pgErr(err)
	}
	if used {
		return errSpaceNotEmpty
	}
	keyID, wrapped, err := p.spaceKeys.newSpaceKey()
	if err != nil {
		return err
	}
	_, err = p.q().Exec(ctx, `INSERT INTO namespace_keys(key_id,workspace_id,project_id,wrapped_dek,kek_id) VALUES($1,$2,$3,$4,$5)`,
		keyID, s.WorkspaceID, s.ProjectID, wrapped, p.spaceKeys.current)
	return pgErr(err)
}

// SpaceKeyRewrap counts what memoryd -rewrap-keys did.
type SpaceKeyRewrap struct {
	KEKID     string `json:"kek_id"`
	Rewrapped int    `json:"rewrapped"`
	Current   int    `json:"current"`
	Failed    int    `json:"failed"`
}

// RewrapSpaceKeys moves every namespace key to the current KEK in one transaction. It runs on
// the schema owner's connection only: row security hides the keys from any other role, and a
// count of none would say the old KEK can go. A row no held KEK opens is counted as failed and
// left as it is.
func (p *Postgres) RewrapSpaceKeys(ctx context.Context) (SpaceKeyRewrap, error) {
	out := SpaceKeyRewrap{}
	if p == nil || p.pool == nil || p.tx != nil {
		return out, ErrInvalid
	}
	if p.spaceKeys == nil {
		return out, &StoreProblem{"no key-encryption key is set; set MEMORY_KEK to the new key", ErrInvalid}
	}
	out.KEKID = p.spaceKeys.current
	err := p.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		db, ok := tx.(*Postgres)
		if !ok {
			return ErrUnavailable
		}
		if err := requireOwnerConnection(ctx, db.q()); err != nil {
			return err
		}
		rows, err := db.spaceKeyRows(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err = db.rewrapSpaceKey(ctx, row, &out); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

func (p *Postgres) spaceKeyRows(ctx context.Context) ([]spaceKeyRow, error) {
	rows, err := p.q().Query(ctx, `SELECT key_id,kek_id,wrapped_dek FROM namespace_keys ORDER BY key_id FOR UPDATE`)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []spaceKeyRow{}
	for rows.Next() {
		var row spaceKeyRow
		if err = rows.Scan(&row.keyID, &row.kekID, &row.wrapped); err != nil {
			return nil, ErrUnavailable
		}
		out = append(out, row)
	}
	return out, pgErr(rows.Err())
}

func (p *Postgres) rewrapSpaceKey(ctx context.Context, row spaceKeyRow, out *SpaceKeyRewrap) error {
	wrapped, done, err := p.spaceKeys.rewrap(row.keyID, row.kekID, row.wrapped)
	switch {
	case done:
		out.Current++
		return nil
	case errors.Is(err, errSpaceKey):
		out.Failed++
		return nil
	case err != nil:
		return err
	}
	_, err = p.q().Exec(ctx, `UPDATE namespace_keys SET wrapped_dek=$2,kek_id=$3,kek_version=kek_version+1,rewrapped_at=statement_timestamp() WHERE key_id=$1`,
		row.keyID, wrapped, p.spaceKeys.current)
	if err != nil {
		return pgErr(err)
	}
	out.Rewrapped++
	return nil
}
