package memory

import (
	"context"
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
//     person's line back to that person, which again only an administrator of the space may do.
//   - Delete and clear take every level, so only an administrator may (authorizeAllUsers).
//   - The review list shows a person their own level and the shared one (catalog_memory.go).
//
// Settings and directives exist at the shared level only. History stays there too: a person's own
// level gains an audit row with every read, millions over time, so it is reported and left behind.

const (
	spaceCoversEveryone = "everyone"
	spaceCoversOwn      = "own"
	// skipPersonalHistory counts the personal levels whose history stays out of a bundle or clone.
	skipPersonalHistory = "personal_history"
	skipOtherUser       = "other_user"
)

// spaceReader reads one space for a bundle or a clone, with the reader's own rights.
type spaceReader struct {
	s      *Service
	token  string
	d      Decision
	space  Scope    // the shared level
	docs   []string // when set, the documents part takes only these
	now    time.Time
	dry    bool // walks every row and leaves the files' contents alone
	gate   *subScopeGate
	report SpaceReport
}

func (s *Service) newSpaceReader(token string, d Decision, space Scope, docs []string, now time.Time) *spaceReader {
	return &spaceReader{s: s, token: token, d: d, space: space, docs: docs, now: now, report: SpaceReport{Skipped: []SpaceSkip{}},
		gate: &subScopeGate{s: s, token: token, action: "read:memories", d: d, space: space}}
}

func (r *spaceReader) covers(ctx context.Context) string {
	if r.gate.everyone(ctx) {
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
		if !r.gate.reaches(ctx, level) {
			n, err := r.levelRows(ctx, section, level)
			if err != nil {
				return err
			}
			if n > 0 {
				r.report.skip(section, skipOtherUser, n)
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
	return at, imp.gate.reaches(ctx, at)
}
