package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// Ids that the service hashes from a scope and from something the row does not keep: a turn, a file, a caller's key, the
// text of a claim. A rename cannot work them out again, and left alone they would hold their place against a later space
// that takes the old name, since an id is taken once for the whole server. So it gives them an id made from the new name
// and the old id (renamedID), and the space keeps the names it had (formerNames): a lookup makes the id under each of
// them and follows it through the renames since.

// formerNames is a project's record of the names it had, in the order of its renames.
const formerNames = "space-former-names"

// keptIDs are the prefixes of those ids.
var keptIDs = []string{"capture-", "source-receipt-", "source-digest-", "knowledge-"}

func isKeptID(id string) bool {
	return slices.ContainsFunc(keptIDs, func(prefix string) bool { return strings.HasPrefix(id, prefix) })
}

// renamedID is the id that a row with such an id gets when its space takes a name.
func renamedID(to Scope, id string) string {
	i := strings.LastIndexByte(id, '-') + 1
	return id[:i] + ContentHash(structuredText(spaceScope(to))+"\n"+id)
}

// formerScope is a scope under a name its space had.
type formerScope struct {
	Scope
	later []Scope // the names the space took after it, the present one last
}

// id is what an id made under that name is now.
func (f formerScope) id(old string) string {
	for _, to := range f.later {
		old = renamedID(to, old)
	}
	return old
}

// formerScopes are the scopes a scope was before, the last one first.
func formerScopes(ctx context.Context, tx Tx, scope Scope) ([]formerScope, error) {
	names, err := tx.Get(ctx, colJobs, projectScope(scope), scopedSingletonID(formerNames, projectScope(scope)))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []formerScope
	later := []Scope{scope}
	for _, name := range slices.Backward(names.Tags) {
		at := scope
		at.ProjectID = name
		out = append(out, formerScope{Scope: at, later: later})
		later = append([]Scope{at}, later...)
	}
	return out, nil
}

// getNamed reads a row by an id made from its scope, or from one that the scope was before; at is the one it was found
// under. It ends with ErrNotFound and the scope itself.
func getNamed(ctx context.Context, tx Tx, col string, scope Scope, id func(Scope) string) (row Record, at formerScope, err error) {
	at = formerScope{Scope: scope}
	if row, err = tx.Get(ctx, col, scope, id(scope)); !errors.Is(err, ErrNotFound) {
		return row, at, err
	}
	former, e := formerScopes(ctx, tx, scope)
	if e != nil {
		return Record{}, at, e
	}
	for _, f := range former {
		if row, e = tx.Get(ctx, col, scope, f.id(id(f.Scope))); !errors.Is(e, ErrNotFound) {
			return row, f, e
		}
	}
	return Record{}, at, err
}
