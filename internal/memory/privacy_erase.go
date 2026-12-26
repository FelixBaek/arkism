package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Erasing what a search for personal data found (privacy_search.go). Every record goes through the deletion its store
// has, at the level it is kept: what rests on a source goes with the source, in the background, as when one memory is
// erased; the rest is gone when the call returns.

const (
	privacyEraseItems  = 100
	privacyEraseReason = "personal_data_erasure"
)

// privacyErasableStores hold what a person says, what was made of it and what an agent did with it. What a skill, a
// knowledge document, an automation or a setting says is changed or deleted where that is kept.
var privacyErasableStores = append(slices.Clone(privacySourcedStores), colJobs, "memory_relations", colTopicDigests, colUserDigests, colReflections, colMergeProposals,
	colDirectives, colMentalModels, colWikiPages, colObservations, colUsageSessions, colSessionArchives, colWorkCheckpoints, "agent_runs", "tool_calls", storeEntities, storeRetrievalTraces)

// privacySourcedStores go first: what else rests on their sources is out of use with them.
var privacySourcedStores = []string{"sources", colMemories, "memory_candidates"}

func privacyErasable(store string, r Record) bool {
	switch store {
	case colJobs: // an uploaded document and its uploads, and other finished work a person may delete
		return r.Kind == fileExtractDocKind || operableJobKinds[r.Kind]
	case "sources":
		return !strings.Contains(r.Kind, "skill") // the text of a skill
	case colWikiPages:
		return wikiPageOf(r) != nil // not a folder
	}
	return slices.Contains(privacyErasableStores, store)
}

type PrivacyEraseInput struct {
	Scope  Scope           `json:"scope"`
	Query  string          `json:"q"`
	Items  []PrivacyRecord `json:"items"`
	DryRun bool            `json:"dry_run,omitempty"` // erase nothing, only say what would go
}

// PrivacyErasure is a deletion the server ends in the background; GET /v1/privacy/deletions/{id} at this level says how
// far it is.
type PrivacyErasure struct {
	ID      string `json:"id"`
	UserID  string `json:"user_id,omitempty"`
	AgentID string `json:"agent_id,omitempty"`
}

type PrivacyEraseFailure struct {
	PrivacyRecord
	Code string `json:"code"`
}

type PrivacyEraseOutput struct {
	Erased    int                   `json:"erased"` // records that are gone, go in the background, or no longer said the phrase
	Deletions []PrivacyErasure      `json:"deletions"`
	Failed    []PrivacyEraseFailure `json:"failed"`
	Takes     []PrivacyRecord       `json:"takes,omitempty"` // dry run: other records that rest on the same sources, or were written from what goes, and go too
}

// Why a record that is out of use is not erased.
const (
	privacyCodeHeld   = "legal_hold"
	privacyCodeFailed = "deletion_failed"
)

// privacyTarget is a record that goes with the sources a privacy deletion names, or as the work it names.
type privacyTarget struct {
	item PrivacyRecord
	ids  []string
}

// privacyEraser erases the records of one level.
type privacyEraser struct {
	s             *Service
	token         string
	level         Scope
	phrase        privacyPhrase
	out           *PrivacyEraseOutput
	dry           bool
	sources, work []privacyTarget
	loose, gone   []string // dry run: memories that go by themselves, and what goes with a source and may be cited
}

// ErasePersonalData erases records a search found, unless one no longer says the phrase.
func (s *Service) ErasePersonalData(ctx context.Context, token string, in PrivacyEraseInput) (PrivacyEraseOutput, error) {
	out := PrivacyEraseOutput{Deletions: []PrivacyErasure{}, Failed: []PrivacyEraseFailure{}}
	if in.DryRun {
		out.Takes = []PrivacyRecord{}
	}
	phrase, err := newPrivacyPhrase(in.Query)
	if err != nil {
		return out, err
	}
	if len(in.Items) == 0 || len(in.Items) > privacyEraseItems {
		return out, invalidf("items: 1 to %d records", privacyEraseItems)
	}
	levels := map[Scope]map[string][]string{}
	for _, item := range in.Items {
		if !slices.Contains(privacyErasableStores, item.Collection) || !validRunLabel(item.ID, 256) {
			return out, invalidf("items: records of the kinds a search marks as erasable")
		}
		level := Scope{WorkspaceID: in.Scope.WorkspaceID, ProjectID: in.Scope.ProjectID, UserID: item.UserID, AgentID: item.AgentID}
		if levels[level] == nil {
			levels[level] = map[string][]string{}
		}
		levels[level][item.Collection] = append(levels[level][item.Collection], item.ID)
	}
	if _, err := s.privacyPerson(ctx, token, in.Scope); err != nil {
		return out, err
	}
	for level, stores := range levels {
		e := &privacyEraser{s: s, token: token, level: level, phrase: phrase, out: &out, dry: in.DryRun}
		for i, store := range privacyErasableStores {
			if i == len(privacySourcedStores) {
				e.request(ctx, "source_event", e.free(ctx, "source_event", e.sources))
			}
			if ids := stores[store]; len(ids) > 0 {
				e.store(ctx, store, ids)
			}
		}
		e.request(ctx, "work_checkpoint", e.free(ctx, "work_checkpoint", e.work))
		if err := e.takeDerived(ctx); err != nil {
			return out, err // who is asked must not be told less than what goes
		}
	}
	out.Takes = slices.DeleteFunc(out.Takes, func(taken PrivacyRecord) bool { return slices.Contains(in.Items, taken) })
	return out, ctx.Err()
}

// store erases the records of one store, each as it is now: erasing one may change the next, such as a page that links to it.
func (e *privacyEraser) store(ctx context.Context, store string, ids []string) {
	_, denied := e.s.authorize(ctx, e.token, privacyReadAction(store), e.level, "", "")
	for _, id := range ids {
		item := PrivacyRecord{Collection: store, ID: id, UserID: e.level.UserID, AgentID: e.level.AgentID}
		row, err := privacyRow{}, denied
		if err == nil {
			row, err = e.read(ctx, item)
		}
		switch {
		case err != nil:
			e.done(item, err)
		case store != colSessionArchives && !e.says(row):
			e.done(item, nil)
		case row.rec.PrivacyQuarantined:
			e.again(ctx, item, row.rec)
		case !privacyErasable(store, row.rec):
			e.done(item, ErrInvalid)
		default:
			e.erase(ctx, item, row.rec)
		}
	}
}

func (e *privacyEraser) says(row privacyRow) bool {
	_, _, said := e.phrase.inDoc(row.doc)
	return said
}

// again looks at a record that an erasure took out of use before: it goes on, a legal hold keeps the record, or it
// failed and is asked for once more.
func (e *privacyEraser) again(ctx context.Context, item PrivacyRecord, r Record) {
	repo, ok := e.s.Repo.(privacySearchStore)
	if !ok {
		e.done(item, ErrUnavailable)
		return
	}
	state, err := repo.PrivacyErasureOf(ctx, e.level, Ref{Collection: item.Collection, ID: item.ID})
	switch {
	case err != nil:
		e.done(item, err)
	case state == privacyHeld:
		e.out.Failed = append(e.out.Failed, PrivacyEraseFailure{PrivacyRecord: item, Code: privacyCodeHeld})
	case state != privacyFailed:
		e.done(item, nil)
	case item.Collection == colWorkCheckpoints:
		e.work = append(e.work, privacyTarget{item, []string{item.ID}})
	default:
		ids := []string{}
		if slices.Contains(privacySourcedStores, item.Collection) {
			ids, err = e.sourcesOf(ctx, item, r)
		}
		if err == nil && len(ids) == 0 {
			e.out.Failed = append(e.out.Failed, PrivacyEraseFailure{PrivacyRecord: item, Code: privacyCodeFailed})
			return
		}
		if err != nil {
			e.done(item, err)
			return
		}
		e.sources = append(e.sources, privacyTarget{item, ids})
	}
}

// read is the record as it is now. One that is gone or cannot say the phrase is not found.
func (e *privacyEraser) read(ctx context.Context, item PrivacyRecord) (privacyRow, error) {
	repo, ok := e.s.Repo.(privacySearchStore)
	if !ok {
		return privacyRow{}, ErrUnavailable
	}
	rows, _, _, err := repo.PrivacyRows(ctx, privacyRowsQuery{Store: item.Collection, Space: e.level, Users: []string{item.UserID}, IDs: []string{item.ID}, Phrase: e.phrase,
		After: privacyKey{UserID: item.UserID, AgentID: item.AgentID}, Limit: 1})
	switch {
	case err != nil:
		return privacyRow{}, err
	case len(rows) == 0 || rows[0].AgentID != item.AgentID:
		return privacyRow{}, ErrNotFound
	case rows[0].doc == nil:
		return privacyRow{}, ErrUnavailable
	}
	return rows[0], nil
}

// done counts one record as erased, or says why it is not. One that went with another is gone all the same.
func (e *privacyEraser) done(item PrivacyRecord, err error) {
	if err == nil || errors.Is(err, ErrNotFound) {
		e.out.Erased++
		return
	}
	code, _ := errorResponse(err)
	if errors.Is(err, errPrivacyHeld) {
		code = privacyCodeHeld
	}
	e.out.Failed = append(e.out.Failed, PrivacyEraseFailure{PrivacyRecord: item, Code: code})
}

func (e *privacyEraser) erase(ctx context.Context, item PrivacyRecord, r Record) {
	switch item.Collection {
	case colWorkCheckpoints:
		e.work = append(e.work, privacyTarget{item, []string{item.ID}})
		return
	case "sources", colMemories, "memory_candidates":
		ids, err := e.sourcesOf(ctx, item, r)
		if err == nil && len(ids) > 0 {
			e.sources = append(e.sources, privacyTarget{item, ids})
			return
		}
		if err != nil {
			e.done(item, err)
			return
		}
	}
	if e.dry {
		if item.Collection == colMemories {
			e.loose = append(e.loose, item.ID)
			if r.Proposal != nil { // the entry it was reviewed as
				e.takes(e.level, *r.Proposal)
			}
		}
		e.done(item, nil)
		return
	}
	e.done(item, e.s.eraseRecord(ctx, e.token, e.level, item, r))
}

// sourcesOf is the source itself, or the sources a memory rests on that are still there, for a memory out of use also
// the ones out of use with it.
func (e *privacyEraser) sourcesOf(ctx context.Context, item PrivacyRecord, r Record) ([]string, error) {
	if item.Collection == "sources" {
		return []string{item.ID}, nil
	}
	cited := []string{r.SourceEventID}
	for _, source := range r.Sources {
		cited = append(cited, source.SourceID)
	}
	slices.Sort(cited)
	cited = slices.DeleteFunc(slices.Compact(cited), func(id string) bool { return id == "" })
	ids := []string{}
	for part := range slices.Chunk(cited, 64) {
		rows, err := e.s.Repo.SourceMetadata(ctx, e.level, part, false)
		if err != nil {
			return nil, err
		}
		for _, source := range rows {
			if !source.PrivacyQuarantined || r.PrivacyQuarantined {
				ids = append(ids, source.ID)
			}
		}
	}
	return ids, nil
}

// free leaves out the targets a legal hold keeps, so that they need not be looked for by halves.
func (e *privacyEraser) free(ctx context.Context, kind string, targets []privacyTarget) []privacyTarget {
	if len(targets) == 0 {
		return nil
	}
	held := map[PrivacyRecord]bool{}
	err := e.s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		clear(held)
		for _, t := range targets {
			impact := PrivacyImpact{Records: []Ref{{Collection: t.item.Collection, ID: t.item.ID}}}
			if kind == "source_event" {
				impact.SourceEventIDs = t.ids
			}
			switch err := checkPrivacyOverlap(ctx, tx, e.level, "", kind, impact, false); {
			case errors.Is(err, ErrConflict):
				held[t.item] = true
			case err != nil:
				return err
			}
		}
		return nil
	})
	if err != nil {
		for _, t := range targets {
			e.done(t.item, err)
		}
		return nil
	}
	return slices.DeleteFunc(targets, func(t privacyTarget) bool {
		if held[t.item] {
			e.out.Failed = append(e.out.Failed, PrivacyEraseFailure{PrivacyRecord: t.item, Code: privacyCodeHeld})
		}
		return held[t.item]
	})
}

// request asks for a privacy deletion that takes the targets along.
func (e *privacyEraser) request(ctx context.Context, kind string, targets []privacyTarget) {
	if len(targets) == 0 {
		return
	}
	ids := []string{}
	for _, t := range targets {
		ids = append(ids, t.ids...)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	err := error(nil)
	if len(ids) <= 64 || len(targets) == 1 {
		for part := range slices.Chunk(ids, 64) {
			if err = e.take(ctx, kind, part); err != nil {
				break
			}
		}
		// Only a record that cannot go is looked for by halves. When the server is too busy, asking again and again
		// makes it worse.
		if len(targets) == 1 || !errors.Is(err, ErrConflict) && !errors.Is(err, ErrNotFound) {
			for _, t := range targets {
				e.done(t.item, err)
			}
			return
		}
	}
	// One that cannot go now, such as a record on legal hold, must not keep the others.
	half := len(targets) / 2
	e.request(ctx, kind, targets[:half])
	e.request(ctx, kind, targets[half:])
}

// take asks for one privacy deletion, or in a dry run what it would take.
func (e *privacyEraser) take(ctx context.Context, kind string, ids []string) error {
	in := PrivacyDeletionRequest{Scope: e.level, IdempotencyKey: "personal-data-" + ID(), TargetType: kind, TargetIDs: ids, Reason: privacyEraseReason}
	if !e.dry {
		job, err := e.s.RequestPrivacyDeletion(ctx, e.token, in)
		if err == nil {
			e.out.Deletions = append(e.out.Deletions, PrivacyErasure{ID: job.ID, UserID: e.level.UserID, AgentID: e.level.AgentID})
		}
		return err
	}
	impact, err := e.s.previewPrivacyDeletion(ctx, e.token, in)
	if err != nil {
		return err // then nothing of it goes
	}
	e.takes(e.level, impact.Records...)
	for _, ref := range impact.Records {
		if ref.Collection == colMemories || ref.Collection == colObservations {
			e.gone = append(e.gone, ref.ID)
		}
	}
	return nil
}

// eraseRecord erases what no source and no privacy deletion takes along.
func (s *Service) eraseRecord(ctx context.Context, token string, level Scope, item PrivacyRecord, r Record) error {
	switch item.Collection {
	case colJobs:
		return s.eraseJob(ctx, token, level, r)
	case colDirectives:
		return s.DeleteDirective(ctx, token, item.ID, DirectiveDeleteInput{Scope: level, ExpectedRevision: r.Revision})
	case colMentalModels:
		return s.DeleteMentalModel(ctx, token, level, item.ID, r.Revision)
	case colWikiPages:
		return s.eraseWikiPage(ctx, token, level, r)
	case colObservations:
		return s.eraseObservation(ctx, token, level, item.ID)
	case colUsageSessions:
		_, err := s.DeleteSessions(ctx, token, SessionDeleteInput{Scope: level, IDs: []string{item.ID}})
		return err
	case colSessionArchives:
		return s.eraseConversation(ctx, token, level, item.ID)
	case storeEntities:
		_, err := s.DeleteEntity(ctx, token, item.ID, EntityScopeInput{Scope: level})
		return err
	case storeRetrievalTraces:
		return s.deleteRetrievalTrace(ctx, token, level, item.ID)
	}
	err := s.Delete(ctx, token, item.Collection, item.ID, ChangeInput{Scope: level, ExpectedRevision: r.Revision})
	if errors.Is(err, ErrConflict) && item.Collection == "memory_relations" && s.losesMember(ctx, level, r) {
		return nil
	}
	return err
}

// losesMember reports whether a memory an open conflict is about is erased: the conflict loses its words with it, in the
// background. One between two memories that stay, also because of a legal hold, waits for a person's decision and cannot
// be deleted.
func (s *Service) losesMember(ctx context.Context, level Scope, r Record) bool {
	return slices.ContainsFunc(r.Relations, func(member Ref) bool {
		rec, err := s.Repo.Get(ctx, member.Collection, level, member.ID)
		if err != nil || !rec.PrivacyQuarantined {
			return errors.Is(err, ErrNotFound)
		}
		repo, ok := s.Repo.(privacySearchStore)
		if !ok {
			return false
		}
		state, err := repo.PrivacyErasureOf(ctx, level, member)
		return err == nil && state == privacyPurgingDerived
	})
}

// eraseJob deletes a finished job. An upload keeps the words of its file, and goes with the document it made.
func (s *Service) eraseJob(ctx context.Context, token string, scope Scope, r Record) error {
	document := ""
	switch {
	case r.Kind == fileExtractDocKind:
		document = r.ID
	case r.FileExtract != nil:
		document = r.FileExtract.Document
	}
	if document != "" {
		if _, err := s.DeleteExtractDocument(ctx, token, document, WikiScopeInput{Scope: scope}); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	_, err := s.DeleteOperation(ctx, token, r.ID, OperationChangeInput{Scope: scope}) // one that no document lists any more
	return err
}

func (s *Service) eraseObservation(ctx context.Context, token string, scope Scope, id string) error {
	d, err := s.derivedHuman(ctx, token, colObservations, scope, id)
	if err != nil {
		return err
	}
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colObservations, scope, id)
		if err != nil {
			return err
		}
		return eraseObservationText(ctx, tx, scope, cur, d.PrincipalID, time.Now().UTC())
	})
}

// eraseWikiPage deletes a page and then the row that stays of it: its address is made of the title.
func (s *Service) eraseWikiPage(ctx context.Context, token string, scope Scope, r Record) error {
	if r.Status != "deleted" {
		if _, err := s.DeleteWikiPage(ctx, token, r.ID, WikiPageDeleteInput{Scope: scope, ExpectedRevision: r.Revision}); err != nil {
			return err
		}
	}
	d, err := s.wikiAuthorize(ctx, token, "write:"+colWikiPages, scope, r.ID, "", roleHuman)
	if err != nil {
		return err
	}
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		left, err := tx.Get(ctx, colWikiPages, scope, r.ID)
		if err != nil {
			return err
		}
		if left.Status != "deleted" {
			return ErrConflict // written anew in between
		}
		if err := tx.Delete(ctx, colWikiPages, scope, r.ID, left.Revision); err != nil {
			return err
		}
		return audit(ctx, tx, scope, d.PrincipalID, "erase:"+colWikiPages, r.ID)
	})
}

func (s *Service) eraseConversation(ctx context.Context, token string, scope Scope, id string) error {
	d, err := s.authorize(ctx, token, "delete:"+colSessionArchives, scope, id, "")
	if err != nil {
		return err
	}
	return s.sessionArchiveTransaction(ctx, func(ctx context.Context, tx Tx) error {
		erased, err := eraseSessionArchive(ctx, tx, scope, id, s.sessionArchiveNow())
		if err != nil || !erased {
			return err
		}
		return audit(ctx, tx, scope, d.PrincipalID, "delete:"+colSessionArchives, id)
	})
}

func (s *Service) deleteRetrievalTrace(ctx context.Context, token string, scope Scope, id string) error {
	d, err := s.authorize(ctx, token, "delete:"+storeRetrievalTraces, scope, id, "")
	if err != nil {
		return err
	}
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		store, ok := tx.(interface {
			DeleteRetrievalTrace(context.Context, Scope, string) error
		})
		if !ok {
			return ErrUnavailable
		}
		if err := store.DeleteRetrievalTrace(ctx, scope, id); err != nil {
			return err
		}
		return audit(ctx, tx, scope, d.PrincipalID, "delete:"+storeRetrievalTraces, id)
	})
}
