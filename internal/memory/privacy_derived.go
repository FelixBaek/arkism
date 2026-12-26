package memory

import (
	"context"
	"slices"
	"strings"
)

// What goes with an erased memory although it rests on no source of its own (digest_erasure.go), named for the person
// before anything goes: the rule an approved memory became, which everyone in the space shares, and the answers of query
// pages that cite it; of a memory without a source also the digests and observations written from it and the memories a
// dream made of it.

type privacyDerivedStore interface {
	// PrivacyDerivedOf names the records of a level that were written from one of the memories and still hold text.
	PrivacyDerivedOf(ctx context.Context, level Scope, memories []string) ([]Ref, error)
	// PrivacyRulesOf returns the rules of the space that one of the memories became.
	PrivacyRulesOf(ctx context.Context, level Scope, memories []string) ([]Record, error)
}

// takes adds records to what a dry run names.
func (e *privacyEraser) takes(level Scope, refs ...Ref) {
	for _, ref := range refs {
		taken := PrivacyRecord{Collection: ref.Collection, ID: ref.ID, UserID: level.UserID, AgentID: level.AgentID}
		if !slices.Contains(e.out.Takes, taken) {
			e.out.Takes = append(e.out.Takes, taken)
		}
	}
}

func (e *privacyEraser) takeDerived(ctx context.Context) error {
	if len(e.loose)+len(e.gone) == 0 {
		return nil
	}
	store, ok := e.s.Repo.(privacyDerivedStore)
	if !ok {
		return ErrUnavailable
	}
	cited := slices.Concat(e.gone, e.loose)
	for next := e.loose; len(next) > 0; { // a dream may have worked with what an earlier one made
		refs, err := store.PrivacyDerivedOf(ctx, e.level, next)
		if err != nil {
			return err
		}
		next = nil
		for _, ref := range refs {
			if slices.Contains(cited, ref.ID) {
				continue
			}
			e.takes(e.level, ref)
			cited = append(cited, ref.ID)
			if ref.Collection == colMemories || ref.Collection == "memory_candidates" {
				next = append(next, ref.ID)
			}
		}
	}
	rules, err := store.PrivacyRulesOf(ctx, e.level, cited)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if rule.Directive != nil && rule.Directive.Independent { // one a person wrote anew is their own text and stays
			memory, err := e.s.Repo.Get(ctx, colMemories, e.level, rule.Proposal.ID)
			if err != nil {
				return err
			}
			if rule.Text != strings.TrimSpace(memory.Text) {
				continue
			}
		}
		e.takes(rule.Scope, Ref{Collection: colDirectives, ID: rule.ID})
	}
	return e.takeAnswers(ctx, cited)
}

// takeAnswers names the query pages an answer of which cites one of ids: that answer goes, the page stays.
func (e *privacyEraser) takeAnswers(ctx context.Context, ids []string) error {
	lister, ok := e.s.Repo.(statusLister)
	if !ok {
		return ErrUnavailable
	}
	for _, status := range mentalModelStatuses {
		err := walkStatusRows(ctx, lister, e.level, colMentalModels, status, func(row Record) error {
			if row.MentalModel == nil {
				return nil
			}
			m := *row.MentalModel
			_, said := scrubRevisions(m.History, ids)
			if dropCitedRevisions(&m, ids) || said {
				e.takes(e.level, Ref{Collection: colMentalModels, ID: row.ID})
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

const privacyDerivedSQL = `SELECT collection,id FROM memory_records WHERE workspace_id=$1 AND project_id=$2 AND user_id=$3 AND agent_id=$4
 AND collection=ANY($6) AND doc->>'content_erased' IS DISTINCT FROM 'true' AND (doc->'dream_derived_from' ?| $5 OR EXISTS (
  SELECT 1 FROM jsonb_path_query(doc,'$.digest.members[*].id') AS id WHERE id#>>'{}'=ANY($5)) OR EXISTS (
  SELECT 1 FROM jsonb_path_query(doc,'$.observation.source_memories[*].id') AS id WHERE id#>>'{}'=ANY($5)))
 ORDER BY collection,id`

func (p *Postgres) PrivacyDerivedOf(ctx context.Context, level Scope, memories []string) ([]Ref, error) {
	if checkScope(level) != nil {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, privacyDerivedSQL, level.WorkspaceID, level.ProjectID, level.UserID, level.AgentID, memories,
		[]string{colMemories, "memory_candidates", colTopicDigests, colUserDigests, colObservations})
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	refs := []Ref{}
	for rows.Next() {
		var ref Ref
		if err := rows.Scan(&ref.Collection, &ref.ID); err != nil {
			return nil, pgErr(err)
		}
		refs = append(refs, ref)
	}
	return refs, pgErr(rows.Err())
}

func (p *Postgres) PrivacyRulesOf(ctx context.Context, level Scope, memories []string) ([]Record, error) {
	rules := []Record{}
	for after := ""; ; {
		page, err := p.selectRecords(ctx, colDirectives, projectScope(level), `id>$6 AND doc->'proposal'->>'collection'=$7 AND doc->'proposal'->>'id'=ANY($8)`,
			[]any{after, colMemories, memories}, "id ASC", 1000)
		if rules = append(rules, page...); err != nil || len(page) < 1000 {
			return rules, err
		}
		after = page[len(page)-1].ID
	}
}
