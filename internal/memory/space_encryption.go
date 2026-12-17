package memory

import (
	"context"
	"slices"
)

// Space encryption setting (Phase 8-1).
//
// A person turns encryption on with the space setting encryption: "on". The store then makes the
// space's data key (space_keys.go) in the same transaction and seals the body text of every
// memory, candidate, source, observation, reflection and work checkpoint written afterwards
// (space_seal.go). Rules of v1:
//
//   - Only a person sets it (PUT/PATCH config are human-only); a template or an imported bundle
//     never turns it on.
//   - It is refused for a space that already holds rows of those collections: they would stay
//     plaintext. There is no migration step for existing rows yet.
//   - It cannot be turned off: the data key stays until the space is erased.
//   - Keyword search (exact and full-text) is off in the space; recall uses the vector lane
//     (plus relation when asked), so a space without an embedder finds nothing by search.
//   - Retrieval traces keep no query text for the space (query_withheld).
const spaceEncryptionOn = "on"

// errSpaceEncryptionOff refuses turning encryption off.
var errSpaceEncryptionOff = invalidf("encryption: an encrypted space cannot be turned back to plaintext")

// spaceEncryptionStore is the store side of turning encryption on (Postgres).
type spaceEncryptionStore interface {
	EnableSpaceEncryption(context.Context, Scope) error
}

// encrypted reports whether the space's settings turn encryption on.
func (c *SpaceConfig) encrypted() bool { return c != nil && c.Encryption == spaceEncryptionOn }

func validSpaceEncryption(v string) error {
	if v != "" && v != spaceEncryptionOn {
		return invalidf("encryption: \"on\" or empty")
	}
	return nil
}

// changeSpaceEncryption runs inside the config transaction: on creates the data key, off is refused.
func changeSpaceEncryption(ctx context.Context, tx Tx, scope Scope, before, after string) error {
	switch {
	case before == after:
		return nil
	case before == spaceEncryptionOn:
		return errSpaceEncryptionOff
	}
	store, ok := tx.(spaceEncryptionStore)
	if !ok {
		return reasonError{ErrUnavailable, "encryption: this store cannot encrypt a space"}
	}
	return store.EnableSpaceEncryption(ctx, spaceScope(scope))
}

// encryptedSearchModes keeps an encrypted space's recall off the keyword lanes: exact and fts
// read the body text the store keeps sealed. With nothing left the space searches by vector.
func encryptedSearchModes(in *SearchInput) {
	modes := slices.DeleteFunc(slices.Clone(in.Modes), func(m string) bool { return m == "exact" || m == "fts" })
	if len(modes) == 0 {
		modes, in.spaceModes = []string{"vector"}, true
		if in.RelatedTo != nil {
			modes = append(modes, "relation")
		}
	}
	in.Modes = modes
}

// withholdEncryptedQuery drops the query text of a trace in an encrypted space; an unreadable
// setting withholds it too.
func (s *Service) withholdEncryptedQuery(ctx context.Context, t *RetrievalTrace) {
	if t.Query == "" {
		return
	}
	settings, err := s.spaceSettings(ctx, t.Scope)
	if err != nil || settings.encrypted() {
		t.Query, t.QueryWithheld = "", true
	}
}
