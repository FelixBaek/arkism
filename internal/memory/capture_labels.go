package memory

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/secretscan"
)

// Extraction labels a claim may carry beyond its kind. Each one only marks the
// candidate; a person still approves it, and only that approval acts on a label:
// a rule becomes a directive, stated relations become knowledge graph edges, and
// a temporary request keeps the expiry it was captured with.

const (
	ruleTagPrefix           = "rule:"
	decisionStatusTagPrefix = "decision_status:"
	temporaryTag            = "temporary"
	// temporaryCandidateTTL is the default life of a "this time only" request: the
	// candidate expires unreviewed after it, and an approved memory keeps the same end date.
	temporaryCandidateTTL = 7 * 24 * time.Hour
	entityRelationsMax    = 8
	ruleDirectivePriority = 50
)

var (
	claimRules            = []string{"always", "never"}
	claimDecisionStatuses = []string{"proposed", "confirmed", "dropped"}
	// temporaryWords are request words that limit a statement to now, in the extractor's
	// languages; the extractor's own temporary flag covers the rest. "temporarily" is left out:
	// it mostly describes a lasting fact ("when the DB is temporarily down, retry"), and so are 오늘 하루,
	// 이번 주만 and 지금만 ("오늘 하루 한 일을 매일 정리한다"): with a permission oneTimePermission knows them.
	temporaryWords = regexp.MustCompile(`(?i)이번만|이번 한 ?번만|이번에만|오늘만|당분간|일단 지금은|this time only|just this once|only this time|for now\b|for today only|just for today|tonight only`)
	// temporaryKinds are the request kinds the words apply to: in a lesson, decision or event
	// "this time only" describes what happened, and expiring it would lose a lasting memory.
	temporaryKinds = []string{"user", "procedural"}
)

// EntityRelationInput is one relation the caller states between two entity names of
// the same claim (role, team, reports-to). It becomes a graph edge only when a person
// approves the memory.
type EntityRelationInput struct {
	Source   string `json:"source" bson:"source"`
	Relation string `json:"relation" bson:"relation"`
	Target   string `json:"target" bson:"target"`
}

// validClaimExtras checks the extraction labels: a known rule or status, a status only on
// a decision, and relations whose ends are names the claim states.
func validClaimExtras(c CaptureClaim) bool {
	if c.Rule != "" && !slices.Contains(claimRules, c.Rule) || c.DecisionStatus != "" && (c.Kind != "decision" || !slices.Contains(claimDecisionStatuses, c.DecisionStatus)) ||
		len(c.Relations) > entityRelationsMax {
		return false
	}
	stated := func(name string) bool {
		return slices.ContainsFunc(c.Entities, func(e EntityInput) bool { return entityKey(e.Name) == entityKey(name) })
	}
	for _, r := range c.Relations {
		if !graphLabel.MatchString(r.Relation) || containsSecret(r.Relation) || !stated(r.Source) || !stated(r.Target) || entityKey(r.Source) == entityKey(r.Target) {
			return false
		}
	}
	return true
}

// claimTemporary: the extractor said so, or a request's own words limit it to now. A one-time
// permission ("이번 배포에서는 리뷰 없이 진행해도 된다") is temporary whatever its kind: approved as a
// lasting decision it would wave every later run through the step it skips.
func claimTemporary(c CaptureClaim) bool {
	return c.Temporary || slices.Contains(temporaryKinds, c.Kind) && temporaryWords.MatchString(c.Text) || oneTimePermission(c.Kind, c.Text)
}

// oneTimePermission: a permission limited to now. A lesson or an event that tells of one ("이번만 건너뛰었다가
// 장애가 났다") describes what happened and is not one.
func oneTimePermission(kind, text string) bool {
	return kind != "lesson" && kind != "episodic" && secretscan.OneTimePermission(text)
}

// claimExtraTags are the system tags of the extraction labels (callers' plain tags cannot hold ':').
func claimExtraTags(c CaptureClaim) []string {
	var tags []string
	if c.Rule != "" {
		tags = append(tags, ruleTagPrefix+c.Rule)
	}
	if c.DecisionStatus != "" {
		tags = append(tags, decisionStatusTagPrefix+c.DecisionStatus)
	}
	if claimTemporary(c) {
		tags = append(tags, temporaryTag)
	}
	return tags
}

// claimExpiry is a temporary request's default end date, else nil.
func claimExpiry(c CaptureClaim, now time.Time) *time.Time {
	if !claimTemporary(c) {
		return nil
	}
	at := now.UTC().Add(temporaryCandidateTTL).Truncate(time.Millisecond)
	return &at
}

// ruleOf is the rule tag's value of a record, or "".
func ruleOf(r Record) string {
	for _, t := range r.Tags {
		if v, ok := strings.CutPrefix(t, ruleTagPrefix); ok && slices.Contains(claimRules, v) {
			return v
		}
	}
	return ""
}

// ruleDirective turns an approved rule memory into the active directive. A person's approval
// adopts any rule; the worker's automated approval adopts only a rule the person stated outright,
// never one inferred. It runs in the approval transaction, so both land or neither does.
func ruleDirective(ctx context.Context, tx Tx, memory Record, d Decision) error {
	rule := ruleOf(memory)
	automated := d.Role == roleService && dreamRunning(ctx) && statedByUser(memory)
	if rule == "" || d.Role != roleHuman && !automated {
		return nil
	}
	return adoptDirective(ctx, tx, memory, d)
}

// adoptDirective stores the active directive of a memory that carries a rule, linked to that memory.
func adoptDirective(ctx context.Context, tx Tx, memory Record, d Decision) error {
	rule, scope := ruleOf(memory), projectScope(memory.Scope)
	if e := checkDirectiveCapacity(ctx, tx, scope, d.PrincipalID, ""); e != nil {
		return e
	}

	title := ""
	if len(memory.Keywords) > 0 {
		title = strings.TrimSpace(memory.Keywords[0])
	}
	if title == "" || len([]rune(title)) > directiveTitleMaxRunes {
		title = map[string]string{"always": "항상 지킬 규칙", "never": "하지 말 것"}[rule]
	}
	// The directive meets every check a directive created by hand meets (length, private span, secret).
	in := DirectiveInput{Scope: scope, Title: title, Rule: memory.Text, Priority: ruleDirectivePriority, AppliesTo: "both"}
	if err := validDirectiveInput(in); err != nil {
		return err
	}
	now := time.Now().UTC()
	dir := Record{ID: ID(), Scope: scope, Kind: directiveKind, Status: "active", Revision: 1, Text: strings.TrimSpace(in.Rule), Tags: []string{},
		Directive: &Directive{Title: in.Title, Priority: in.Priority, AppliesTo: in.AppliesTo, SourceScope: &memory.Scope, SourceRule: rule}, Proposal: &Ref{Collection: colMemories, ID: memory.ID, Revision: memory.Revision},
		CreatedAt: now, UpdatedAt: now, CreatedBy: d.PrincipalID, CreatedByType: d.Role}
	if err := tx.Insert(ctx, colDirectives, dir); err != nil {
		return err
	}
	return audit(ctx, tx, scope, d.PrincipalID, "create:directive", dir.ID)
}

// memoryRules are the directives of one memory.
type memoryRules struct {
	inForce bool    // an active one
	kept    bool    // one that needs no change: active, or a person's to turn on
	retired *Record // the one that retired with the memory
}

func rulesOfMemory(ctx context.Context, tx Tx, memory Record) (memoryRules, error) {
	var out memoryRules
	lister, scope := listerOf(ctx, tx), projectScope(memory.Scope)
	if lister == nil {
		return out, ErrUnavailable
	}
	for _, status := range []string{statusActive, "inactive"} {
		if e := walkStatusRows(ctx, lister, scope, colDirectives, status, func(r Record) error {
			if r.Directive == nil || r.Proposal == nil || r.Proposal.Collection != colMemories || r.Proposal.ID != memory.ID {
				return nil
			}
			own := r.Directive.Independent
			if !own && (r.Directive.SourceScope == nil || directiveSourceDrifted(memory, r)) {
				return nil
			}
			switch {
			case status == statusActive:
				out.inForce, out.kept = true, true
			case own:
				out.kept = true
			default:
				out.retired = &r
			}
			return nil
		}); e != nil {
			return out, e
		}
	}
	return out, nil
}

// reinstateRule enforces the rule of a memory a person brought back. The directive that retired with
// the memory returns; one a person turned off or rewrote is theirs and stays as it is, and one a
// person deleted stays deleted.
func reinstateRule(ctx context.Context, tx Tx, memory Record, d Decision) error {
	if ruleOf(memory) == "" {
		return nil
	}
	rules, e := rulesOfMemory(ctx, tx, memory)
	if e != nil || rules.kept {
		return e
	}
	scope, retired := projectScope(memory.Scope), rules.retired
	if retired == nil {
		if _, e := tx.Get(ctx, colJobs, scope, deletedRuleID(scope, memory.ID)); !errors.Is(e, ErrNotFound) {
			return e
		}
		return ruleDirective(ctx, tx, memory, d)
	}
	if e := checkDirectiveCapacity(ctx, tx, scope, d.PrincipalID, retired.ID); e != nil {
		return e
	}
	prev := retired.Revision
	retired.Status, retired.Revision, retired.UpdatedAt = statusActive, prev+1, time.Now().UTC()
	if e := tx.Replace(ctx, colDirectives, *retired, prev); e != nil {
		return e
	}
	return audit(ctx, tx, scope, d.PrincipalID, "restore:directive:source", retired.ID)
}

const deletedRuleKind = "deleted_rule"

func deletedRuleID(scope Scope, memoryID string) string {
	return "deleted-rule-" + ContentHash(structuredText(scope) + "\n" + memoryID)[:40]
}

// markRuleDeleted notes, without any text, that a person deleted the rule a memory became, so that
// restoring the memory does not bring it back.
func markRuleDeleted(ctx context.Context, tx Tx, rule Record, principal string) error {
	if rule.Proposal == nil || rule.Proposal.Collection != colMemories {
		return nil
	}
	id := deletedRuleID(rule.Scope, rule.Proposal.ID)
	if _, err := tx.Get(ctx, colJobs, rule.Scope, id); !errors.Is(err, ErrNotFound) {
		return err
	}
	now := time.Now().UTC()
	return tx.Insert(ctx, colJobs, Record{ID: id, Scope: rule.Scope, Kind: deletedRuleKind, Status: JobStatusDone, Revision: 1,
		CreatedBy: principal, CreatedByType: roleHuman, CreatedAt: now, UpdatedAt: now})
}

// applyEntityRelations writes the relations a person approved with a memory as graph
// edges between the memory's named entities, the memory as their evidence. Best effort,
// like the entity pass before it: an approval never fails on it.
func (s *Service) applyEntityRelations(ctx context.Context, actor string, r Record) {
	kg, ok := s.Repo.(knowledgeGraphStore)
	store, err := s.entityStore()
	if len(r.EntityRelations) == 0 || r.ApprovedBy == "" || !ok || err != nil {
		return
	}
	edges, err := approvedEntityRelations(ctx, store, r)
	if err != nil {
		slog.Warn("entity relations after approval: graph unreadable", "memory", r.ID, "error", err)
		return
	}
	for _, edge := range edges {
		edge.AssertedBy = actor
		if err := kg.PutKnowledgeRelation(ctx, edge); err != nil {
			slog.Warn("entity relation after approval not stored", "memory", r.ID, "error", err)
		}
	}
}

func approvedEntityRelations(ctx context.Context, store namedEntityStore, r Record) ([]KnowledgeRelation, error) {
	g, err := loadEntityGraph(ctx, store, r.Scope)
	if err != nil {
		return nil, err
	}
	if g.truncated {
		return nil, ErrUnavailable
	}
	var edges []KnowledgeRelation
	for _, rel := range r.EntityRelations {
		src, okS, e := approvedEntityNode(g, r, rel.Source)
		if e != nil {
			return nil, e
		}
		dst, okT, e := approvedEntityNode(g, r, rel.Target)
		if e != nil {
			return nil, e
		}
		if !okS || !okT || src == dst {
			continue
		}
		edge := KnowledgeRelation{KnowledgeRelationInput: KnowledgeRelationInput{Scope: r.Scope, Source: src, Target: dst, Relation: rel.Relation,
			Evidence: Ref{Collection: colMemories, ID: r.ID, Revision: r.Revision}}}
		edges = append(edges, edge)
	}
	return edges, nil
}

// approvedEntityNode resolves a relation endpoint name. A name alone must
// identify exactly one live endpoint. A unique explicit type supplied by the
// approved memory can narrow it; never choose by order.
func approvedEntityNode(g *entityGraph, r Record, name string) (GraphEntity, bool, error) {
	types := map[string]bool{}
	for _, e := range r.Entities {
		if entityKey(e.Name) == entityKey(name) && e.Type != "" && e.Type != entityTypeConcept {
			types[e.Type] = true
		}
	}
	// Extraction can reuse a pre-existing generic concept for a stated
	// type. Prefer exact typed nodes; otherwise preserve only an unambiguous
	// generic match, as the extraction resolver already does.
	exact := false
	for _, c := range g.byKey[entityKey(name)] {
		if !c.Deleted && types[c.Type] {
			exact = true
		}
	}
	var found GraphEntity
	for _, c := range g.byKey[entityKey(name)] {
		if c.Deleted || len(types) == 1 && (exact && !types[c.Type] || !exact && c.Type != entityTypeConcept) {
			continue
		}
		if found.ID != "" && found.ID != c.ID {
			return GraphEntity{}, false, ErrConflict
		}
		found = GraphEntity{Kind: namedEntityKind, ID: c.ID}
	}
	return found, found.ID != "", nil
}
