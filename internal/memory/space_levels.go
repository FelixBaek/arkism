package memory

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// Levels of a space. A space is one project with every level in it: the level everyone in the
// project shares (no user), each person's own level, and the levels of that person's named agents.
// The app, the hooks and the MCP tools keep memories in the person's own level, so the shared level
// alone holds next to nothing of a space. Everything that handles a whole space follows one rule:
//   - Reading (export, clone, counts) takes the shared level and the reader's own levels, and
//     everyone's for an administrator of the space (subScopeGate). What it leaves out for that
//     reason is counted as other_user, and the manifest's covers says whose levels were read.
//   - Writing (import, clone): each bundle line names its level. A shared line goes to the shared
//     level, the exporter's own line to the own level of the person who imports, and another
//     person's line back to that person, which again only an administrator of the space may do. The
//     report names the people the target does not know, whose lines wait until they are registered.
//   - A template is written and read at the shared level alone.
//   - Delete and clear take every level, so only an administrator may (authorizeAllUsers).
//   - The app's review and memory lists show a person their own level, their agents' levels and the
//     shared one together (personLevels, the levels option of the lists). Each row names its level,
//     and every change to it goes there: a record stays at the level of the sources it came from.
//
// Search and recall take one exact level, so an agent does not find what is kept at another one.
//
// Settings and directives exist at the shared level only. History stays there too: a person's own
// level gains an audit row with every read, millions over time, so it is reported and left behind.

const (
	spaceCoversEveryone = "everyone"
	spaceCoversOwn      = "own"
	// skipPersonalHistory counts the personal levels whose history stays out of a bundle or clone.
	skipPersonalHistory = "personal_history"
	skipOtherUser       = "other_user"
	// skipPersonal counts what a template leaves with the people it belongs to.
	skipPersonal = "personal"
)

// spaceReader reads one space for a bundle or a clone, with the reader's own rights.
type spaceReader struct {
	s     *Service
	token string
	d     Decision
	space Scope    // the shared level
	docs  []string // when set, the documents part takes only these
	now   time.Time
	dry   bool // walks every row and leaves the files' contents alone
	// template keeps to the shared level: a template is handed to others, and what a person keeps for themselves is not theirs.
	template bool
	gate     *subScopeGate
	report   SpaceReport
}

func (s *Service) newSpaceReader(token string, d Decision, space Scope, docs []string, now time.Time) *spaceReader {
	return &spaceReader{s: s, token: token, d: d, space: space, docs: docs, now: now, report: SpaceReport{Skipped: []SpaceSkip{}},
		gate: &subScopeGate{s: s, token: token, action: "read:memories", d: d, space: space}}
}

// covers names the personal levels a bundle holds; a template holds none.
func (r *spaceReader) covers(ctx context.Context) string {
	switch {
	case r.template:
		return ""
	case r.gate.everyone(ctx):
		return spaceCoversEveryone
	}
	return spaceCoversOwn
}

// spaceLevelCollection is the collection whose rows say which levels a section has.
func spaceLevelCollection(section string) string {
	switch section {
	case spaceSectionKnowledge:
		return colKnowledgeSources
	case spaceSectionAttachments:
		return colArtifacts
	case spaceSectionDocuments:
		return colJobs
	}
	return section
}

// eachLevel calls read for every level of the section the reader reaches, the shared one first, and
// counts the rows of the others. The lines read emits name their level.
func (r *spaceReader) eachLevel(ctx context.Context, section string, emit func(spaceBundleLine) error, read func(level Scope, emit func(spaceBundleLine) error) error) error {
	levels, err := r.s.spaceSubScopes(ctx, r.space, spaceLevelCollection(section))
	if err != nil {
		return err
	}
	for _, level := range levels {
		if why := r.levelSkip(ctx, level); why != "" {
			n, err := r.levelRows(ctx, section, level)
			if err != nil {
				return err
			}
			if n > 0 {
				r.report.skip(section, why, n)
			}
			continue
		}
		err = read(level, func(l spaceBundleLine) error {
			if l.File == nil { // a file line names its level itself (SpaceBundleFile)
				l.UserID, l.AgentID = level.UserID, level.AgentID
			}
			return emit(l)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// levelSkip says why the reader leaves a level out, "" when it reads it.
func (r *spaceReader) levelSkip(ctx context.Context, level Scope) string {
	switch {
	case r.template && level != r.space:
		return skipPersonal
	case !r.gate.reaches(ctx, level):
		return skipOtherUser
	}
	return ""
}

// personLevels are the levels a person's lists show together: the scope's own first, then the shared one and those of
// this person's agents, as far as they hold a row of the collection in one of the statuses (none given: in any).
func (s *Service) personLevels(ctx context.Context, scope Scope, collection string, statuses ...string) ([]Scope, error) {
	store, ok := s.Repo.(interface {
		PersonLevels(context.Context, Scope, string, []string, int) ([]Scope, error)
	})
	if !ok {
		return nil, ErrUnavailable
	}
	levels, err := store.PersonLevels(ctx, scope, collection, statuses, spaceSubScopeMax+1)
	if err != nil || len(levels) > spaceSubScopeMax {
		return nil, ErrUnavailable
	}
	levels = append(levels, scope)
	slices.SortFunc(levels, personLevelOrder(scope))
	return slices.Compact(levels), nil
}

func personLevelOrder(own Scope) func(a, b Scope) int {
	return func(a, b Scope) int {
		switch {
		case a == b:
			return 0
		case a == own:
			return -1
		case b == own:
			return 1
		}
		return cmp.Or(cmp.Compare(a.UserID, b.UserID), cmp.Compare(a.AgentID, b.AgentID))
	}
}

type levelsAuditedKey struct{}

// auditLevels writes the one audit row of a list over several levels, at the scope that was asked for. The reads of the
// single levels then write none (auditListRead): the app repeats these lists every few seconds, and the shared level
// would gain a row for each person every time.
func (s *Service) auditLevels(ctx context.Context, scope Scope, actor, action string) (context.Context, error) {
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error { return audit(ctx, tx, scope, actor, action, "") })
	return context.WithValue(ctx, levelsAuditedKey{}, true), err
}

func auditListRead(ctx context.Context, tx Tx, scope Scope, actor, action string) error {
	if ctx.Value(levelsAuditedKey{}) != nil {
		return nil
	}
	return audit(ctx, tx, scope, actor, action, "")
}

// auditList is auditListRead for a list that needs no other transaction.
func (s *Service) auditList(ctx context.Context, scope Scope, actor, action string) error {
	if ctx.Value(levelsAuditedKey{}) != nil {
		return nil
	}
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error { return audit(ctx, tx, scope, actor, action, "") })
}

// levelCursor is where the next page of pageLevels starts: a level, and the list's own cursor inside it.
type levelCursor struct {
	UserID  string `json:"user_id"`
	AgentID string `json:"agent_id"`
	After   string `json:"after"`
	Binding string `json:"binding"`
}

// pageLevels fills one page of a list from the levels one after another, the scope's own first, so a page of a long list
// costs what it did. read returns how many rows of a level it took and that level's own cursor for the rest. A level that
// was emptied since the cursor was given is passed over, and so is one the caller may not read.
func pageLevels(scope Scope, levels []Scope, limit int, cursor, binding string, read func(level Scope, limit int, after string) (int, string, error)) (string, error) {
	at := levelCursor{UserID: scope.UserID, AgentID: scope.AgentID}
	if cursor != "" {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
		if len(cursor) > 2048 || err != nil || json.Unmarshal(raw, &at) != nil || structuredText(at) != string(raw) || at.Binding != binding {
			return "", errPageCursor
		}
	}
	next := func(level Scope, after string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(structuredText(levelCursor{level.UserID, level.AgentID, after, binding})))
	}
	from, order := scope, personLevelOrder(scope)
	from.UserID, from.AgentID = at.UserID, at.AgentID
	for i, level := range levels {
		if order(level, from) < 0 {
			continue
		}
		after := ""
		if level == from {
			after = at.After
		}
		n, rest, err := read(level, limit, after)
		if err != nil && level != scope && errors.Is(err, ErrDenied) {
			continue
		}
		if err != nil {
			return "", err
		}
		if limit -= n; rest != "" {
			return next(level, rest), nil
		}
		if limit < 1 && i+1 < len(levels) {
			return next(levels[i+1], ""), nil
		}
		if limit < 1 {
			break
		}
	}
	return "", nil
}

// eachPersonLevel calls read for the levels in turn. A level around the scope that the caller may not read is left out.
func eachPersonLevel(scope Scope, levels []Scope, read func(Scope) error) error {
	for _, level := range levels {
		if err := read(level); err != nil && (level == scope || !errors.Is(err, ErrDenied)) {
			return err
		}
	}
	return nil
}

// levelRows counts what one level holds of a section.
func (r *spaceReader) levelRows(ctx context.Context, section string, level Scope) (int, error) {
	if section == spaceSectionEntities {
		store, err := r.s.entityStore()
		if err != nil {
			return 0, err
		}
		entities, err := store.NamedEntities(ctx, level, entityScanLimit)
		return len(entities), err
	}
	n := 0
	err := eachCatalogRecord(ctx, r.s.Repo, level, spaceLevelCollection(section), func(rec Record) error {
		if section != spaceSectionDocuments || rec.Kind == fileExtractDocKind {
			n++
		}
		return nil
	})
	return n, err
}

// personalHistory reports the personal levels whose history the bundle leaves behind.
func (r *spaceReader) personalHistory(ctx context.Context, section string) error {
	levels, err := r.s.spaceSubScopes(ctx, r.space, section)
	if n := len(slices.DeleteFunc(levels, func(l Scope) bool { return l == r.space })); n > 0 {
		r.report.skip(section, skipPersonalHistory, n)
	}
	return err
}

// level is where the importer puts a line of the given level, and whether the caller may write there.
// Only a person takes over the exporter's own lines. A file of format version 1 or 2 names no
// exporter; its file lines keep their user.
func (imp *spaceImporter) level(ctx context.Context, userID, agentID string) (Scope, bool) {
	if userID == "" && agentID == "" {
		return imp.scope, true
	}
	at := Scope{WorkspaceID: imp.scope.WorkspaceID, ProjectID: imp.scope.ProjectID, UserID: userID, AgentID: agentID}
	if userID != "" && userID == imp.m.ExportedBy && imp.d.Role == roleHuman {
		at.UserID = imp.d.PrincipalID
	}
	if imp.gate == nil {
		imp.gate = &subScopeGate{s: imp.s, token: imp.token, action: "write:memory_candidates", d: imp.d, space: imp.scope}
	}
	ok := imp.gate.reaches(ctx, at)
	if ok && at.UserID != "" && at.UserID != imp.d.PrincipalID {
		if imp.people == nil {
			imp.people = map[string]bool{}
		}
		imp.people[at.UserID] = true
	}
	return at, ok
}
