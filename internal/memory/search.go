package memory

import (
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

type SearchInput struct {
	ConversationContext bool `json:"conversation_context,omitempty"`
	WholeItems          bool `json:"whole_items,omitempty"`
	BestEffortLanes     bool `json:"best_effort_lanes,omitempty"`
	// AggregateItems lets a question asking for every instance return up to twice limit memories (recall_aggregate.go).
	AggregateItems      bool `json:"aggregate_items,omitempty"`
	optionalFailures    *[]string
	conversationRecords map[Ref]Record
	contextView         *ContextInvocationView
	finalRejected       func(Hit, string, string)
	SearchCriteria
	RelatedTo       *Ref     `json:"related_to,omitempty"`
	IncludeInactive bool     `json:"include_inactive,omitempty"`
	Modes           []string `json:"modes,omitempty"`
	BudgetTokens    int      `json:"budget_tokens,omitempty"`
	TokenEncoding   string   `json:"token_encoding,omitempty"`
	RunID           string   `json:"run_id,omitempty"`
	Destination     string   `json:"destination,omitempty"`
	Purpose         string   `json:"purpose,omitempty"`
	// Runtime (route only) drops skills labelled unsupported on it.
	Runtime string `json:"runtime,omitempty"`
	// Category (/v1/skills/route only) keeps the skills of one category, as SkillCategory names it.
	Category string `json:"category,omitempty"`
	// ExtraCandidates (route only): the caller's own MCP servers and plugins, judged beside the skills.
	ExtraCandidates []SkillCandidate `json:"extra_candidates,omitempty"`
	Scope           Scope            `json:"scope"`
	Query           string           `json:"query"`
	Limit           int              `json:"limit"`
	MaxChars        int              `json:"max_chars"`
	// ExpandCausal adds memories up to GraphDepth active causal links from the top hits (recall_lanes.go).
	ExpandCausal bool `json:"expand_causal,omitempty"`
	// Explain returns each hit's lane ranks and rerank score (recall_lanes.go).
	Explain bool `json:"explain,omitempty"`
	// Timezone (IANA) is the calendar time words like "yesterday" resolve in; empty is the space's default_timezone.
	Timezone string `json:"timezone,omitempty"`
	// Locale (a BCP 47 tag such as en-GB) is the reader's locale for callers that cannot send
	// Accept-Language; it outranks the header. An unusable value is dropped, not refused.
	Locale string `json:"locale,omitempty"`
	// QueryTime is the "now" time words and recency resolve against (default: the server clock),
	// so "yesterday" can be asked as of a past moment.
	QueryTime *time.Time `json:"query_time,omitempty"`
	// GraphDepth is how many steps the graph and causal lanes walk from the top hits (default 2, at most 3).
	GraphDepth int `json:"graph_depth,omitempty"`
	// IncludeGraph adds the entity_graph lane: memories that name an entity related, over a
	// knowledge graph relation valid now, to an entity a top hit names (recall_entity_graph.go).
	IncludeGraph bool `json:"include_graph,omitempty"`
	// MinScore (0..1) drops hits whose final score is below it; explain counts them.
	MinScore float64 `json:"min_score,omitempty"`
	// Rerank false skips every reranker for this search; omitted or true keeps the server
	// default; "model" also lets the server model reorder the head (recall_model_rerank.go).
	Rerank RerankChoice `json:"rerank,omitempty"`
	// PreferObservations leaves out memories an approved observation in the result was written from.
	// Unset takes the space's recall_quality.prefer_observations.
	PreferObservations *bool `json:"prefer_observations,omitempty"`
	// Expand lets the server model add sub-queries to a plain memory recall (recall_expand.go).
	// Unset takes the space's recall_quality.expand.
	Expand *bool `json:"expand,omitempty"`
	// Include attaches "sources" (bounded source excerpts) and "entities" (names) to memory hits.
	Include []string `json:"include,omitempty"`
	// IncludeOptions bounds each include part by tokens (recall_include.go).
	IncludeOptions *IncludeOptions `json:"include_options,omitempty"`
	// LaneWeights scales each lane's pull in fusion over the space's (recall_weights.go).
	LaneWeights map[string]float64 `json:"lane_weights,omitempty"`
	// TemporalWindow is the temporal lane's [from, to) instead of time words in the query:
	// memories in it rank higher, the others still match (recall_floors.go).
	TemporalWindow *TemporalWindow `json:"temporal_window,omitempty"`
	// RecencyWeight scales how much age lowers a memory's score: 0 ignores age, 1 is the default,
	// 2 lets a stale memory fall to nothing instead of half. Kinds that never go stale stay unaffected.
	RecencyWeight *float64 `json:"recency_weight,omitempty"`
	// TemporalWindows explicitly compares up to four intervals through one deduplicated lane.
	TemporalWindows []TemporalWindow `json:"temporal_windows,omitempty"`
	// MinScores drops lane hits and reranked hits below per-stage floors (recall_floors.go).
	MinScores *MinScores `json:"min_scores,omitempty"`
	// RerankOptions lets the model rerank and the recall decision engine also drop off-topic hits and near-duplicates.
	RerankOptions     *RerankOptions `json:"rerank_options,omitempty"`
	literalIdentifier string
	skillBodyLimit    *int // Optional MCP load budget, applied before skill selection.
	retrievalQuery    string
	// space is the resolved space settings (space_settings.go); spaceModes marks Modes the space set, not the caller.
	space      *SpaceConfig
	spaceModes bool
	// pinned: memories a context build already injected ahead of this search
	// (crew_pins.go); the receipt lists them first and the search hits after.
	pinned []Ref
	// client and session label the receipt (which coding agent, which of its sessions). They come
	// from request headers, not the body, so older servers that reject unknown fields keep working.
	client, session string
	// locale is the request's Locale, else its Accept-Language, which notices follow when the space sets no memory_language.
	locale string
	// windowTopic is what the question asks about in the period its words name (recall_window_topic.go).
	windowTopic []string
	// queryVector and querySpace are the recall's embedded query, reused by the provisional lane.
	queryVector []float64
	querySpace  string
	// expanded are the sub-queries' lanes, expandStatus and expandQueries the explain outcome (recall_expand.go).
	expanded      []expandedQuery
	expandStatus  string
	expandQueries []string
}

func searchModeEnabled(modes []string, mode string) bool {
	return len(modes) == 0 || slices.Contains(modes, mode)
}
func validSearchModes(modes []string) bool {
	if len(modes) > 4 {
		return false
	}
	for i, mode := range modes {
		if !slices.Contains([]string{"exact", "fts", "vector", "relation"}, mode) || slices.Contains(modes[:i], mode) {
			return false
		}
	}
	return true
}

// ScoredHit is a fused hit with its RRF score and the lane indexes that found it.
type ScoredHit struct {
	Hit
	Score float64
	Lanes []int
}

// laneByReason names the lane each search reason comes from (existing policy).
var laneByReason = map[string]string{reasonExactKeyword: "exact", reasonTextSearch: "keyword", reasonVector: "vector", "relation": "relation", reasonTemporal: "temporal", reasonGraph: "graph", reasonCausal: "causal", reasonSemantic: "semantic", reasonEntityGraph: "entity_graph"}

// hitLanes lists the lanes that found a fused hit, in a fixed order.
func hitLanes(reasons []string) []string {
	lanes := []string{}
	for _, lane := range recallLaneNames {
		for _, r := range reasons {
			if laneByReason[r] == lane {
				lanes = append(lanes, lane)
				break
			}
		}
	}
	return lanes
}

// Fuse uses ordinal positions only. Provider similarities are never accepted.
func Fuse(lists [][]Hit, limit int) []Hit {
	scored := FuseScored(lists, limit)
	out := make([]Hit, len(scored))
	for i, r := range scored {
		out[i] = r.Hit
	}
	return out
}

// FuseScored is Fuse with each hit's score kept, for measurement (existing policy).
func FuseScored(lists [][]Hit, limit int) []ScoredHit { return fuseWeighted(lists, limit, nil) }

// fuseWeighted is FuseScored with per-lane weights (recall_weights.go): a weight w
// counts a hit at lane rank r as if it were at rank r/w, so a boosted lane's rank r
// beats another lane's rank s exactly when r < w*s, whatever the pool size.
func fuseWeighted(lists [][]Hit, limit int, weights map[string]float64) []ScoredHit {
	if limit <= 0 {
		return []ScoredHit{}
	}
	merged := map[string]*fusedEntry{}
	for lane, list := range lists {
		mergeFusionLane(merged, lane, list, weights)
	}
	rows := make([]*fusedEntry, 0, len(merged))
	for _, r := range merged {
		rows = append(rows, r)
	}
	sortFused(rows)
	out := make([]ScoredHit, 0, min(limit, len(rows)))
	for _, r := range rows {
		if len(out) >= limit {
			break
		}
		r.Hit.Authority = AuthorityDataOnly
		out = append(out, r.ScoredHit)
	}
	return out
}

const (
	fusionRankOffset         = 60
	fusionExactKeywordWeight = 2.0
)

type fusedEntry struct {
	ScoredHit
	key            string
	keywordCredits map[string]float64
}

// mergeFusionLane adds one lane's hits, in rank order, to the fused entries.
func mergeFusionLane(merged map[string]*fusedEntry, lane int, list []Hit, weights map[string]float64) {
	seen := map[string]bool{}
	for position, hit := range list {
		key := hit.Origin + ":" + hit.Collection + ":" + hit.ID
		if seen[key] {
			continue
		}
		seen[key] = true
		entry := merged[key]
		if entry == nil {
			hit.Reasons = slices.Clone(hit.Reasons)
			hit.laneRanks, hit.laneCredits, hit.boosted, hit.reranked = map[string]int{}, nil, false, false
			entry = &fusedEntry{ScoredHit: ScoredHit{Hit: hit}, key: key}
			merged[key] = entry
		}
		entry.Lanes = append(entry.Lanes, lane)
		for _, reason := range hit.Reasons {
			if name, ok := laneByReason[reason]; ok {
				if best := entry.laneRanks[name]; best == 0 || position+1 < best {
					entry.laneRanks[name] = position + 1
				}
				break
			}
		}
		if entry.VectorMatch == nil && hit.VectorMatch != nil {
			entry.VectorMatch = hit.VectorMatch
		}
		credit := entry.dedupeKeywordCredit(hit.keywordQueryKey, fusionHitWeight(hit)/(fusionRankOffset+float64(position+1)/laneWeight(weights, hit.Reasons)))
		entry.Score += credit
		entry.noteLaneCredit(hit.Reasons, credit)
		for _, reason := range hit.Reasons {
			if !slices.Contains(entry.Hit.Reasons, reason) {
				entry.Hit.Reasons = append(entry.Hit.Reasons, reason)
			}
		}
	}
}

// noteLaneCredit adds one lane's fusion credit to the hit's per-lane breakdown, under the lane its first
// lane reason names (other when none does).
func (e *fusedEntry) noteLaneCredit(reasons []string, credit float64) {
	if credit == 0 {
		return
	}
	lane := "other"
	for _, reason := range reasons {
		if name, ok := laneByReason[reason]; ok {
			lane = name
			break
		}
	}
	if e.laneCredits == nil {
		e.laneCredits = map[string]float64{}
	}
	e.laneCredits[lane] += credit
}

func fusionHitWeight(hit Hit) float64 {
	if slices.ContainsFunc(hit.Reasons, isGroundedSubjectReason) {
		return fusionExactKeywordWeight
	}
	if slices.Contains(hit.Reasons, "exact_keyword") {
		weight := fusionExactKeywordWeight
		if hit.termShare > 0 {
			weight *= hit.termShare
		}
		return weight
	}
	if slices.ContainsFunc(hit.Reasons, isNeighborReason) {
		weight := graphLaneWeight
		if slices.Contains(hit.Reasons, reasonEntityGraph) {
			weight = entityGraphLaneWeight
		}
		return weight * math.Pow(graphHopDecay, float64(max(hit.graphHops, 1)-1))
	}
	if hit.termShare > 0 {
		return hit.termShare
	}
	return 1.0
}

// dedupeKeywordCredit treats equivalent FTS queries as the same evidence, even
// when query wording changed: keep the best surviving rank without adding
// repeated lexical votes.
func (e *fusedEntry) dedupeKeywordCredit(queryKey string, credit float64) float64 {
	if queryKey == "" {
		return credit
	}
	if e.keywordCredits == nil {
		e.keywordCredits = map[string]float64{}
	}
	prior := e.keywordCredits[queryKey]
	e.keywordCredits[queryKey] = max(prior, credit)
	return max(0, credit-prior)
}

func sortFused(rows []*fusedEntry) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Hit.Trust != b.Hit.Trust {
			return a.Hit.Trust > b.Hit.Trust
		}
		if !a.Hit.UpdatedAt.Equal(b.Hit.UpdatedAt) {
			return a.Hit.UpdatedAt.After(b.Hit.UpdatedAt)
		}
		return a.key < b.key
	})
}

func (s *Service) Search(ctx context.Context, token string, in SearchInput) (ContextBundle, error) {
	if in.Locale != "" {
		if !localeTag.MatchString(in.Locale) {
			return ContextBundle{}, invalidf("locale: %q is not a language tag such as \"ko\" or \"en-US\"", recallLabel(in.Locale, 64))
		}
		in.locale = in.Locale
	}
	return withOperation(s, ctx, token, OpRecall, in.Scope, in, func() (ContextBundle, error) {
		start := time.Now()
		out, actor, err := s.searchWithActor(ctx, token, in)
		if err == nil {
			s.attachSessionLane(ctx, token, in, &out)
			s.traceRecall(ctx, in, actor, out, start)
		}
		return out, err
	})
}

var errSearchPurpose = invalidf("purpose: must be answer, knowledge, skills, self_improvement, risk or skill_validation")

// The HTTP permission and the retrieval lane must resolve the same collection.
func searchCollection(purpose string) (string, bool) {
	switch purpose {
	case "", "answer", "knowledge":
		return colMemories, true
	case "skills":
		return colSkillVersions, true
	case "self_improvement", "risk", "skill_validation":
		return colReflections, true
	default:
		return "", false
	}
}

// authorizeSearch checks the search grant, then gives the search its space's settings.
func (s *Service) authorizeSearch(ctx context.Context, token, collection string, in *SearchInput, searchContent string) (Decision, error) {
	d, err := s.authorize(ctx, token, "search:"+collection, in.Scope, "", searchContent)
	if err == nil {
		err = s.applySpaceSearch(ctx, collection, in)
	}
	if err == nil {
		err = s.resolveFuzzyTags(ctx, in)
	}
	return d, err
}

// retrieval is what the search lanes read: the retrieval query when one was derived, and
// for diverse memory recall twice the limit so selectDiverse has distinct facts to swap in.
func (in SearchInput) retrieval(collection string) SearchInput {
	if in.retrievalQuery != "" {
		in.Query = in.retrievalQuery
	}
	if pool := in.candidatePool(collection); pool > 0 {
		in.Limit = pool
	} else if localExpandOn(in, collection) {
		// The requested output size must not decide which candidates may
		// compete for a slot. Keep this bounded pool identical at limits 10
		// and 50; all authorization and relevance gates still run on it.
		in.Limit = localRecallCandidateLimit
	} else if collection == colMemories && !in.IncludeInactive && in.space.recallQuality().diversityOn() {
		in.Limit = min(2*in.Limit, 50)
	}
	return in
}

// Keep the search actor inside the service for multi-step consumers.
func (s *Service) searchWithActor(ctx context.Context, token string, in SearchInput) (ContextBundle, Decision, error) {
	searchContent, err := prepareSearchInput(&in)
	if err != nil {
		return ContextBundle{}, Decision{}, err
	}
	out := ContextBundle{Authority: "data_only_untrusted", Items: []Hit{}}
	if err := boundSearchInput(&in); err != nil {
		return out, Decision{}, err
	}
	ctx = withLaneClock(ctx, in.Explain)
	collection, ok := searchCollection(in.Purpose)
	if !ok {
		return out, Decision{}, invalidf("purpose: unknown purpose %q", recallLabel(in.Purpose, 64))
	}
	if e := knownSearchKinds(collection, in.Kinds); e != nil {
		return out, Decision{}, e
	}
	d, e := s.authorizeSearch(ctx, token, collection, &in, searchContent)
	if e != nil {
		return out, Decision{}, e
	}
	var anchor Record
	if in.RelatedTo != nil {
		anchor, e = s.readRelationAnchor(ctx, token, in, d)
		if e != nil {
			return ContextBundle{}, Decision{}, e
		}
	}
	run, err := s.searchRun(ctx, token, in, d)
	if err != nil {
		return ContextBundle{}, Decision{}, err
	}
	in.configureLiteralLookup(collection)
	in.readPeriod(collection, s.recallClock(in))
	queryVector, querySpace, degraded, memoryErr := s.searchQueryVector(ctx, in, d, searchContent)
	if memoryErr != nil {
		return out, Decision{}, ErrUnavailable
	}
	lists, memoryErr := s.searchLists(ctx, token, collection, in.retrieval(collection), queryVector, querySpace)
	if memoryErr != nil {
		return out, Decision{}, ErrUnavailable
	}
	relationLane := -1
	if in.RelatedTo != nil {
		start := time.Now()
		hits, err := s.Repo.SearchRelatedMemories(ctx, in, anchor)
		laneClockOf(ctx).since("relation", start)
		if err != nil {
			return ContextBundle{}, Decision{}, err
		}
		relationLane = len(lists)
		lists = append(lists, hits)
	}
	out.Degraded = s.withoutWorker(ctx, in.Scope, queryVector, lists, degraded)
	// Recheck source liveness and scope after every search lane; search indexes
	// are not authorization authorities.
	historyRecords := map[string]Record{}
	if e = s.cleanSearchLanes(ctx, token, in, d, collection, anchor, run, relationLane, queryVector, querySpace, historyRecords, &out, lists); e != nil {
		return ContextBundle{}, Decision{}, e
	}
	filterContextViewLanes(lists, in.contextView)
	filterContextViewHistory(historyRecords, in.contextView)
	shadow := s.beginNativeSearchShadow(ctx, in, collection, lists, historyRecords)
	defer shadow.finish()
	shadow.bindFinalRejection(&in)
	clean := func(hits []Hit) ([]Hit, error) {
		one := [][]Hit{hits}
		err := s.cleanSearchLanes(ctx, token, in, d, collection, anchor, run, -1, queryVector, querySpace, historyRecords, &out, one)
		filterContextViewLanes(one, in.contextView)
		return one[0], err
	}
	lists, err = s.appendSubjectLanes(ctx, token, collection, in, lists, clean)
	if err != nil {
		return out, d, err
	}
	in.queryVector, in.querySpace = queryVector, querySpace
	s.expandRecall(ctx, token, &in, d, collection, run, &out)
	if e = s.recallItems(ctx, token, in, d, collection, lists, clean, &out); e != nil {
		return ContextBundle{}, Decision{}, e
	}
	snapshots := map[Ref]string{}
	for _, h := range out.Items {
		snapshots[Ref{Collection: h.Collection, ID: h.ID, Revision: h.Revision}] = searchHitHash(h)
	}
	if e = boundSearchOutput(ctx, in, historyRecords, &out); e != nil {
		return ContextBundle{}, Decision{}, e
	}
	out.ContextID = ID()
	shadow.compute(ctx, s, token, in, d, out)
	out = shadow.serve(out, snapshots)
	usage := searchUsage(run, in, out.Items)
	releaseCommit, err := s.searchCommits.acquire(ctx, in.Scope)
	if err != nil {
		return ContextBundle{}, Decision{}, ErrUnavailable
	}
	defer releaseCommit()
	if e = s.searchPublicationTransaction(ctx, in.Scope, func(ctx context.Context, tx Tx) error {
		shadow.beginFinal()
		return commitSearch(ctx, tx, in, d, anchor, run, out, historyRecords, snapshots, usage)
	}); e != nil {
		shadow.failedFinal(e)
		return ContextBundle{}, Decision{}, e
	}
	shadow.returned(out)
	return s.withIncludes(ctx, token, in, out, d)
}

// boundSearchOutput fits the items, conversation context and token budget to
// the requested bounds.
func boundSearchOutput(ctx context.Context, in SearchInput, historyRecords map[string]Record, out *ContextBundle) error {
	if in.WholeItems {
		boundWholeSearchHits(out, in.MaxChars, historyRecords)
	} else {
		boundSearchHits(out, in.MaxChars, historyRecords)
	}
	if in.ConversationContext {
		boundConversationContext(out, in.MaxChars)
	}
	if in.BudgetTokens > 0 {
		return packContext(ctx, out, in.BudgetTokens, in.TokenEncoding, in.ConversationContext)
	}
	return nil
}

// commitSearch rechecks the anchor, history, items, run and conversation
// context inside the final transaction, then records the usage and audit.
func commitSearch(ctx context.Context, tx Tx, in SearchInput, d Decision, anchor Record, run *Ref, out ContextBundle, historyRecords map[string]Record, snapshots map[Ref]string, usage *ContextUsage) error {
	checked := searchReadTx{Tx: tx}
	if in.RelatedTo != nil {
		if err := verifySearchAnchor(ctx, tx, checked, in, anchor); err != nil {
			return err
		}
	}
	if err := verifySearchHistory(ctx, tx, checked, in, out.History, historyRecords, snapshots); err != nil {
		return err
	}
	if err := verifySearchItems(ctx, checked, in, run, out.Items, snapshots); err != nil {
		return err
	}
	if run != nil {
		if err := verifySearchRun(ctx, checked, in.Scope, run); err != nil {
			return err
		}
	}
	if in.ConversationContext || out.evidenceSelectionFenced {
		if err := verifyConversationContext(ctx, tx, in.Scope, out); err != nil {
			return err
		}
	}
	if err := insertUsageReceipt(ctx, tx, in.Scope, out.ContextID, d.PrincipalID, usage); err != nil {
		return err
	}
	return audit(ctx, tx, in.Scope, d.PrincipalID, "search", ContentHash(in.Query))
}

// prepareSearchInput validates the relation, history and criteria inputs,
// stores the normalized criteria in in, and returns the text to authorize.
func prepareSearchInput(in *SearchInput) (string, error) {
	if in.ConversationContext {
		if in.BudgetTokens < 1 {
			return "", invalidf("budget_tokens: required with conversation_context")
		}
		if !slices.Contains(in.Include, "sources") {
			in.Include = append(slices.Clone(in.Include), "sources")
		}
	}
	view, viewErr := freezeContextView(in.Scope, in.contextView)
	if viewErr != nil {
		return "", viewErr
	}
	in.contextView = view
	if !validSearchRelation(*in) {
		return "", invalidf("related_to: goes together with the relation mode, for an internal answer; needs a collection (sources, memories or evaluations), an id and a revision")
	}
	if in.RelatedTo != nil {
		ref := *in.RelatedTo
		in.RelatedTo = &ref
	}
	if in.IncludeInactive && (in.Purpose != "" && in.Purpose != "answer" || in.Destination != "" && in.Destination != "internal") {
		return "", invalidf("include_inactive: only for an internal answer")
	}
	if !validSearchModes(in.Modes) {
		return "", invalidf("modes: must be exact, fts, vector or relation, each once")
	}
	criteria, err := normalizeSearchCriteria(in.SearchCriteria)
	if err != nil {
		return "", err
	}
	criteria.history = in.IncludeInactive
	in.SearchCriteria = criteria
	if !in.IncludeInactive && in.Filters != nil {
		for _, status := range in.Filters.Statuses {
			if status != "active" {
				return "", invalidf("filters.statuses: only active without include_inactive")
			}
		}
	}
	return searchAuthorizationText(*in, criteria), nil
}

// searchAuthorizationText is the query, or the structured relation, history
// and criteria request when any of them narrows the search.
func searchAuthorizationText(in SearchInput, criteria SearchCriteria) string {
	if in.RelatedTo != nil || in.IncludeInactive || len(in.Kinds) > 0 || in.Filters != nil {
		return structuredText(struct {
			Query           string `json:"query"`
			RelatedTo       *Ref   `json:"related_to,omitempty"`
			IncludeInactive bool   `json:"include_inactive,omitempty"`
			SearchCriteria
		}{in.Query, in.RelatedTo, in.IncludeInactive, criteria})
	}
	return in.Query
}

// validRecencyWeight accepts no weight or one from 0 to 2 (NaN fails both comparisons).
func validRecencyWeight(w *float64) bool { return w == nil || *w >= 0 && *w <= 2 }

// boundSearchInput validates the budget, destination and size bounds and
// fills in the default limit and character budget.
func boundSearchInput(in *SearchInput) error {
	if err := checkFields(
		fieldRule{strings.TrimSpace(in.Query) != "", "query", "required"},
		textRule("query", in.Query, 1000),
		rangeRule("limit", in.Limit, 0, 50),
		rangeRule("max_chars", in.MaxChars, 0, 64000),
		rangeRule("budget_tokens", in.BudgetTokens, 0, 64000),
		oneOfRule("token_encoding", in.TokenEncoding, "", "cl100k_base", "o200k_base"),
		fieldRule{(in.BudgetTokens == 0) == (in.TokenEncoding == ""), "budget_tokens", "goes together with token_encoding"},
		fieldRule{in.Destination == "" || in.Destination == "internal" || destinationPattern.MatchString(in.Destination), "destination", "must be internal or external: and a name"},
		fieldRule{validRecencyWeight(in.RecencyWeight), "recency_weight", "must be 0 to 2"},
	); err != nil {
		return err
	}
	if err := boundRecallOptions(in); err != nil {
		return err
	}
	if in.Limit == 0 {
		in.Limit = 8
	}
	if in.MaxChars == 0 {
		in.MaxChars = 12000
	}
	return nil
}

func searchUsage(run *Ref, in SearchInput, items []Hit) *ContextUsage {
	usage := pinnedUsage(run, in.Purpose, in.pinned)
	usage.ProjectKey, usage.Client, usage.SessionID = in.ProjectKey, in.client, in.session
	for i, h := range items {
		if h.Collection == colMemories && h.Origin == "memory" && !usedRef(usage, h.ID) {
			usage.Items = append(usage.Items, MemoryUse{Memory: Ref{Collection: colMemories, ID: h.ID, Revision: h.Revision}, Rank: len(in.pinned) + i + 1, Score: h.Score, Lanes: h.Lanes})
		}
	}
	return usage
}

// searchLists are the collection's lanes; a plain memory recall also gets the
// lanes of observations (only approved ones survive cleaning) when the caller may read them.
func (s *Service) searchLists(ctx context.Context, token, collection string, in SearchInput, vector []float64, space string) ([][]Hit, error) {
	lists, err := s.Repo.SearchCollection(ctx, collection, in, vector, space)
	if err != nil || collection != colMemories || in.IncludeInactive || in.RelatedTo != nil || in.contextView != nil {
		return lists, err
	}
	// A probe, not a request: a caller without the optional lane recalls memories only, and
	// authorize would write a denial audit row on every such recall.
	if !s.probeAllowed(ctx, token, "read:"+colObservations, in.Scope) {
		return lists, nil
	}
	derived, err := s.Repo.SearchCollection(ctx, colObservations, in, vector, space)
	if err != nil {
		return nil, err
	}
	for _, lane := range derived {
		kept := []Hit{} // a new slice: the store may hand back shared lanes
		for _, h := range lane {
			if h.Collection == colObservations {
				kept = append(kept, h)
			}
		}
		if len(kept) > 0 {
			lists = append(lists, kept)
		}
	}
	return lists, nil
}

func (s *Service) cleanSearchLanes(ctx context.Context, token string, in SearchInput, d Decision, collection string, anchor Record, run *Ref, relationLane int, queryVector []float64, querySpace string, historyRecords map[string]Record, out *ContextBundle, lists [][]Hit) error {
	for i, list := range lists {
		clean := []Hit{}
		for _, h := range list {
			h, ok, e := s.cleanSearchHit(ctx, token, in, d, collection, anchor, run, i == relationLane, queryVector, querySpace, historyRecords, out, h)
			if e != nil {
				return e
			}
			if ok {
				clean = append(clean, h)
			}
		}
		lists[i] = clean
	}
	return nil
}

// searchRun resolves the optional run the search is recorded against.
func (s *Service) searchRun(ctx context.Context, token string, in SearchInput, d Decision) (*Ref, error) {
	if in.RunID == "" {
		return nil, nil
	}
	if len(in.RunID) > 256 || strings.TrimSpace(in.RunID) != in.RunID || containsSecret(in.RunID) {
		return nil, ErrInvalid
	}
	rd, err := s.authorize(ctx, token, "read:agent_runs", in.Scope, in.RunID, "")
	if err != nil {
		return nil, err
	}
	if rd.PrincipalID != d.PrincipalID || rd.Role != d.Role {
		return nil, ErrDenied
	}
	row, err := s.Repo.Get(ctx, "agent_runs", in.Scope, in.RunID)
	if err != nil {
		return nil, err
	}
	if !live(row) {
		return nil, ErrConflict
	}
	if err = checkSources(ctx, s.Repo, row); err != nil {
		return nil, err
	}
	return &Ref{Collection: "agent_runs", ID: row.ID, Revision: row.Revision}, nil
}

// degradedNoWorker marks a search whose meaning lane found nothing in a project the worker has no grant
// in: its records are never embedded, so only words can find them.
const degradedNoWorker = "memory_worker_not_granted"

// withoutWorker adds that code. It asks only when the meaning lane came back empty, as it always does there.
func (s *Service) withoutWorker(ctx context.Context, scope Scope, queryVector []float64, lists [][]Hit, degraded []string) []string {
	if len(queryVector) == 0 || len(lists) > 2 && len(lists[2]) > 0 || s.workerAccess(ctx, scope) != workerAccessMissing {
		return degraded
	}
	return append(degraded, degradedNoWorker)
}

// searchQueryVector embeds the query for the vector lane. A provider failure
// only degrades the lane; a usage-ledger failure is returned.
func (s *Service) searchQueryVector(ctx context.Context, in SearchInput, d Decision, searchContent string) ([]float64, string, []string, error) {
	var degraded []string
	if !searchModeEnabled(in.Modes, "vector") {
		return nil, "", degraded, nil
	}
	if !(d.ExternalTransfer && d.ContentSafe && s.Embedder != nil && safeTransfer(searchContent)) {
		return nil, "", append(degraded, "memory_vector_disabled"), nil
	}
	batch, callErr, e := s.meteredEmbed(ctx, in.Scope, "embedding_query", []string{in.Query}, "query")
	if e != nil {
		return nil, "", degraded, e
	}
	if callErr != nil {
		return nil, "", append(degraded, "memory_vector_unavailable"), nil
	}
	return batch.Items[0].Vector, s.Embedder.Space(), degraded, nil
}

// cleanSearchHit rereads one lane hit and reports whether it stays in the
// lane. Historical records are remembered in historyRecords.
func (s *Service) cleanSearchHit(ctx context.Context, token string, in SearchInput, d Decision, collection string, anchor Record, run *Ref, relationLane bool, queryVector []float64, querySpace string, historyRecords map[string]Record, out *ContextBundle, h Hit) (Hit, bool, error) {
	r, ok := s.searchHitRecord(ctx, in, collection, anchor, run, relationLane, h)
	if !ok {
		return h, false, nil
	}
	why, distanceLimit, partial := h.Reasons, h.vectorDistanceLimit, h.partialKeyword
	h = HitFromRecord(h.Collection, r)
	h.partialKeyword = partial
	if id := in.literalIdentifier; id != "" && !containsLookupIdentifier(h.Text, id) && !containsLookupIdentifier(h.Summary, id) {
		return h, false, nil
	}
	if in.IncludeInactive && !live(r) {
		historyRecords[h.ID] = r
	}
	h.Reasons = why
	if h.Collection == colReflections {
		h.Reasons = append(h.Reasons, "reflection_search")
	}
	if !in.SearchCriteria.matchesHit(h) {
		return h, false, nil
	}
	history, historical := historyRecords[h.ID]
	allowed, ok, e := s.authorizeSearchHit(ctx, token, in, h, history, historical, out)
	if e != nil || !ok {
		return h, false, e
	}
	if allowed.PrincipalID != d.PrincipalID || allowed.Role != d.Role {
		return h, false, ErrDenied
	}
	if slices.Contains(why, reasonVector) {
		h.VectorMatch = verifiedSemanticMatch(r, queryVector, querySpace, distanceLimit)
	}
	if r.Embedding != nil && querySpace != "" && r.Embedding.Space == querySpace && len(r.Embedding.Vector) == len(queryVector) {
		h.vector = r.Embedding.Vector
	}
	if r.Classification != nil {
		h.evidenceSpan = r.Classification.EvidenceSpan
	}
	return h, true, nil
}

// searchHitRecord reads the record behind a lane hit and reports whether it
// is still eligible for this search.
func (s *Service) searchHitRecord(ctx context.Context, in SearchInput, collection string, anchor Record, run *Ref, relationLane bool, h Hit) (Record, bool) {
	if h.Scope != in.Scope || !in.IncludeInactive && h.Status != "active" || len(h.Sources) == 0 {
		return Record{}, false
	}
	if h.Collection != collection && (h.Collection != colObservations || collection != colMemories) {
		return Record{}, false
	}
	r, e := s.Repo.Get(ctx, h.Collection, in.Scope, h.ID)
	if e == nil && relationLane && !relationMatches(in.RelatedTo.Collection, anchor, r) {
		return Record{}, false
	}
	if e != nil || s.searchRecordFiltered(ctx, in, run, h.Collection, r) {
		return Record{}, false
	}
	if h.Collection == colReflections && checkReflection(ctx, s.Repo, r) != nil {
		return Record{}, false
	}
	if h.Collection == "skill_versions" {
		if checkActiveSkill(ctx, s.Repo, r) != nil || r.Analysis == nil {
			return Record{}, false
		}
	}
	return r, true
}

func (s *Service) searchRecordFiltered(ctx context.Context, in SearchInput, run *Ref, col string, r Record) bool {
	return (!in.IncludeInactive && !live(r)) || (in.IncludeInactive && !historySearchable(r)) || !in.SearchCriteria.matchesRecord(r) || (col == colMemories && (r.ApprovedBy == "" || run != nil && !verifiedMemory(r))) || (col == colObservations && !observationRecallable(ctx, s.Repo, r)) || (!strings.HasPrefix(in.Destination, "external:") && checkSources(ctx, s.Repo, r) != nil)
}

// authorizeSearchHit authorizes reading one hit. A filtered hit returns false
// without an error and records its degradation on out.
func (s *Service) authorizeSearchHit(ctx context.Context, token string, in SearchInput, h Hit, history Record, historical bool, out *ContextBundle) (Decision, bool, error) {
	if historical {
		allowed, e := s.authorize(ctx, token, "read:memories", in.Scope, h.ID, structuredText(history))
		if e != nil {
			if !errors.Is(e, ErrDenied) {
				return Decision{}, false, e
			}
			return Decision{}, false, nil
		}
		return allowed, true, nil
	}
	if strings.HasPrefix(in.Destination, "external:") {
		allowed, e := s.authorizeTransfer(ctx, token, "context:read", in.Scope, h.ID, h.Sensitivity, in.Destination, structuredText(h), h.Sources)
		if e != nil {
			if !slices.Contains(out.Degraded, "external_content_filtered") {
				out.Degraded = append(out.Degraded, "external_content_filtered")
			}
			return Decision{}, false, nil
		}
		return allowed, true, nil
	}
	allowed, e := s.authorize(ctx, token, "context:read", in.Scope, h.ID, structuredText(h))
	if e != nil {
		if !slices.Contains(out.Degraded, "context_content_filtered") {
			out.Degraded = append(out.Degraded, "context_content_filtered")
		}
		return Decision{}, false, nil
	}
	return allowed, true, nil
}

// boundSearchHits truncates hit text to the character budget and moves
// historical hits into out.History.
func boundSearchHits(out *ContextBundle, maxChars int, historyRecords map[string]Record) {
	left := maxChars
	bounded := []Hit{}
	for i, h := range out.Items {
		if left == 0 {
			for range len(out.Items) - i {
				noteContextDrop(out, "character_budget")
			}
			break
		}
		text := []rune(h.Text)
		summary := []rune(h.Summary)
		if len(text) > left {
			text = text[:left]
			h.Reasons = append(h.Reasons, "context_text_truncated")
			noteContextDrop(out, "character_truncated")
		}
		h.Text = string(text)
		left -= len(text)
		if len(summary) > left {
			noteContextDrop(out, "summary_truncated")
			summary = summary[:left]
		}
		h.Summary = string(summary)
		left -= len(summary)
		if r, historical := historyRecords[h.ID]; historical {
			out.History = append(out.History, HistoricalHit{Hit: h, ExpiresAt: r.ExpiresAt})
		} else {
			bounded = append(bounded, h)
		}
	}
	out.Items = bounded
}

func verifySearchAnchor(ctx context.Context, tx Tx, checked searchReadTx, in SearchInput, anchor Record) error {
	ref := in.RelatedTo
	r, err := tx.Get(ctx, ref.Collection, in.Scope, ref.ID)
	if err != nil {
		return err
	}
	if structuredText(r) != structuredText(anchor) {
		return ErrConflict
	}
	switch ref.Collection {
	case "sources":
		err = tx.FenceSource(ctx, in.Scope, ref.ID)
	case colMemories:
		err = tx.FenceRelationMember(ctx, in.Scope, colMemories, ref.ID)
	default:
		err = tx.FenceSearchRead(ctx, in.Scope, ref.Collection, ref.ID, ref.Revision)
	}
	if err != nil {
		return err
	}
	return checkRelationAnchor(ctx, checked, ref.Collection, r)
}

func verifySearchHistory(ctx context.Context, tx Tx, checked searchReadTx, in SearchInput, history []HistoricalHit, historyRecords map[string]Record, snapshots map[Ref]string) error {
	for _, h := range history {
		r, err := tx.Get(ctx, colMemories, in.Scope, h.ID)
		if err != nil {
			observeSearchFinalRejection(in, h.Hit, "history", nativeFinalCode(err))
			return err
		}
		if !historySearchable(r) || live(r) || !in.SearchCriteria.matchesRecord(r) || structuredText(r) != structuredText(historyRecords[h.ID]) || searchHitHash(HitFromRecord(colMemories, r)) != snapshots[Ref{Collection: h.Collection, ID: h.ID, Revision: h.Revision}] {
			observeSearchFinalRejection(in, h.Hit, "history", "history_changed")
			return ErrConflict
		}
		if err = tx.FenceRelationMember(ctx, in.Scope, colMemories, r.ID); err != nil {
			observeSearchFinalRejection(in, h.Hit, "history", nativeFinalCode(err))
			return err
		}
		if err = checkSources(ctx, checked, r); err != nil {
			observeSearchFinalRejection(in, h.Hit, "history", nativeFinalCode(err))
			return err
		}
	}
	return nil
}

func verifySearchItems(ctx context.Context, checked searchReadTx, in SearchInput, run *Ref, items []Hit, snapshots map[Ref]string) error {
	for _, h := range items {
		r, err := checked.Get(ctx, h.Collection, in.Scope, h.ID)
		if err != nil {
			observeSearchFinalRejection(in, h, "current", nativeFinalCode(err))
			return err
		}
		if r.ContentErased || !live(r) || !in.SearchCriteria.matchesRecord(r) || r.Revision != h.Revision || h.Collection == colMemories && (r.ApprovedBy == "" || run != nil && !verifiedMemory(r)) || searchHitHash(HitFromRecord(h.Collection, r)) != snapshots[Ref{Collection: h.Collection, ID: h.ID, Revision: h.Revision}] {
			observeSearchFinalRejection(in, h, "current", "item_changed")
			return ErrConflict
		}
		if err = verifySearchItemSources(ctx, checked, in, run, h.Collection, r); err != nil {
			observeSearchFinalRejection(in, h, "current", nativeFinalCode(err))
			return err
		}
	}
	return nil
}

func verifySearchItemSources(ctx context.Context, checked searchReadTx, in SearchInput, run *Ref, col string, r Record) error {
	var err error
	if col == colMemories && run != nil {
		if err = memoryProvenance(ctx, checked, r); err != nil {
			return err
		}
	}
	if strings.HasPrefix(in.Destination, "external:") {
		err = checkTransferSources(ctx, checked, r.Scope, r.Sensitivity, r.Sources)
	} else {
		err = checkSources(ctx, checked, r)
	}
	if err != nil {
		return err
	}
	if col == colSkillVersions {
		if err = checkActiveSkill(ctx, checked, r); err != nil {
			return err
		}
	}
	if col == colReflections {
		if err = checkReflection(ctx, checked, r); err != nil {
			return err
		}
	}
	if col == colObservations && !observationRecallable(ctx, checked, r) {
		return ErrConflict
	}
	return nil
}

func verifySearchRun(ctx context.Context, checked searchReadTx, scope Scope, run *Ref) error {
	row, err := checked.Get(ctx, "agent_runs", scope, run.ID)
	if err != nil {
		return err
	}
	if row.Revision != run.Revision || !live(row) {
		return ErrConflict
	}
	return checkSources(ctx, checked, row)
}

func (s *Service) WorkOnce(ctx context.Context, workerToken string) (result error) {
	// The claimed job's deferred FinishJob runs before this recovery. A panic
	// consumes its attempt and cannot terminate the worker or leak raw content.
	defer func() {
		if recover() != nil {
			result = ErrUnavailable
		}
	}()
	if s.DynamicsLoad != nil {
		defer func() {
			// A hung embedding can spend the iteration deadline; native work then keeps
			// its own bounded substep (plus its finish timeout). A cancellation before
			// the deadline (shutdown) still stops it; one after it waits for that bound.
			dynamicsCtx := ctx
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				dynamicsCtx = context.WithoutCancel(ctx)
			}
			result = errors.Join(result, s.WorkDynamicsOnce(dynamicsCtx, workerToken))
		}()
	}
	if pg, recovery := s.Repo.(*Postgres); !recovery || !pg.erasureOnly {
		if err := s.CheckRestorePublication(ctx); err != nil {
			return err
		}
	}
	// Give both queues one opportunity per worker iteration. Canonical privacy
	// phases must not wait for an embedding backlog to empty; a blocked privacy
	// phase must likewise not prevent its derived-erasure jobs from running.
	privacyErr := s.advancePrivacyOnce(ctx, workerToken)
	job, e := s.Repo.ClaimJob(ctx, time.Now().UTC(), 2*time.Minute)
	if errors.Is(e, ErrNotFound) {
		return privacyErr // nil when the privacy phase made progress
	}
	defer func() {
		if privacyErr != nil && !errors.Is(privacyErr, ErrNotFound) {
			result = errors.Join(result, privacyErr)
		}
	}()
	if e != nil {
		return e
	}
	return s.workClaimed(ctx, workerToken, job)
}

// workClaimed runs a job this worker holds the lease of and settles it, after a panic too.
func (s *Service) workClaimed(ctx context.Context, workerToken string, job Record) (result error) {
	defer func(start time.Time) { observeOperation(job.Kind, result, time.Since(start)) }(time.Now())
	success := false
	handled := false
	defer func() {
		if handled {
			return
		}
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		// Keep why the attempt ended on the row: a job failed after its last
		// attempt otherwise gives an operator nothing to act on.
		job.JobError = ""
		if result != nil {
			job.JobError, _ = errorResponse(result)
		}
		if err := s.Repo.FinishJob(finishCtx, job, success); result == nil && err != nil {
			result = err
		}
	}()
	if job.Attempts > maxJobAttempts {
		return ErrUnavailable
	}
	success, handled, result = s.runClaimedJob(ctx, workerToken, &job)
	return result
}

// runClaimedJob runs one claimed job by kind. success and handled tell
// workClaimed's deferred FinishJob how to settle the claim.
func (s *Service) runClaimedJob(ctx context.Context, workerToken string, job *Record) (success, handled bool, e error) {
	if sourceErasureJob(job.Kind) {
		e := s.eraseSourceMemories(ctx, workerToken, *job)
		return false, e == nil, e
	}
	if e = s.Extensions.beforeJob(ctx, *job); e != nil {
		return false, false, e
	}
	if job.Kind == webhookDeliveryKind {
		success, e = s.deliverWebhook(ctx, job)
		return success, false, e
	}
	if job.Kind == autoDeriveJobKind {
		e = s.runAutoDerive(ctx, workerToken, *job)
		return false, e == nil, e
	}
	if job.Kind == deriveScheduleKind {
		e = s.runDeriveSchedule(ctx, workerToken, *job)
		return false, e == nil, e
	}
	if job.Kind == dreamJobKind {
		if e = s.runDream(ctx, workerToken, *job); errors.Is(e, errDreamBusy) {
			e = s.deferClaimedJob(ctx, *job, time.Minute) // another runner has this scope: look again later
		}
		return false, e == nil, e
	}
	if job.Kind == approvedEntitiesJobKind {
		e = s.runApprovedEntities(ctx, workerToken, *job)
		if errors.Is(e, errSummaryScheduleBusy) {
			e = s.deferClaimedJob(ctx, *job, 30*time.Second)
			return false, e == nil, e
		}
		return e == nil, false, e
	}
	if job.Kind == skillCanaryEvalKind {
		return s.runSkillCanaryJob(ctx, workerToken, *job)
	}
	if job.Kind == localPreviewKind {
		e = s.runLocalPreview(ctx, workerToken, *job)
		return e == nil, false, e
	}
	if job.Kind == captureMergeGateKind {
		e = s.runDeferredMergeGate(ctx, workerToken, *job)
		return e == nil, false, e
	}
	if job.Kind != "embedding" {
		return false, false, ErrInvalid
	}
	success, e = s.embedJob(ctx, workerToken, job)
	if !success && errors.Is(e, ErrUnavailable) && time.Since(job.CreatedAt) < embedOutageWindow {
		// An embedder outage is not a bad input: wait it out without spending
		// attempts, so a restart of the embedder does not lose vectors for good.
		if e = s.deferClaimedJob(ctx, *job, embedOutageDelay); e == nil {
			handled = true
		}
	}
	return success, handled, e
}

// advancePrivacyOnce advances the next due privacy deletion, if any. It
// returns ErrNotFound when no privacy store or phase is waiting.
func (s *Service) advancePrivacyOnce(ctx context.Context, workerToken string) error {
	privacyErr := error(ErrNotFound)
	if privacy, ok := s.Repo.(privacyStore); ok {
		next, nextErr := privacy.NextPrivacyAdvance(ctx, time.Now().UTC())
		privacyErr = nextErr
		if nextErr == nil {
			_, privacyErr = s.AdvancePrivacyDeletion(ctx, workerToken, next.ID, PrivacyRevisionInput{Scope: next.Scope, ExpectedRevision: next.Revision})
		}
	}
	return privacyErr
}

func sourceErasureJob(kind string) bool {
	return kind == sourceMemoryErasureKind || kind == sourceRecordErasureKind || kind == sourceSkillErasureKind || kind == sourceRelationErasureKind || kind == sourceMemoryDependentsErasureKind || isMemoryErasureKind(kind)
}

// embedJob runs one embedding job. The bool reports whether the attempt
// counts as finished; a successful write also advances job.Revision.
func (s *Service) embedJob(ctx context.Context, workerToken string, job *Record) (bool, error) {
	if job.Target == nil || !slices.Contains(embeddableCollections, job.Target.Collection) {
		return true, ErrInvalid
	}
	r, e := s.Repo.Get(ctx, job.Target.Collection, job.Scope, job.Target.ID)
	if e == ErrNotFound {
		return true, nil
	}
	if e != nil {
		return false, e
	}
	if !embeddingEligible(job.Target.Collection, r) {
		return true, nil
	}
	if r.Revision != job.Target.Revision {
		return s.repairStaleEmbedding(ctx, job, r)
	}
	if e = embedSourcesLive(ctx, s.Repo, job.Target.Collection, r); e != nil {
		return true, e
	}
	if job.Target.Collection == colSkillVersions {
		if e = checkActiveSkill(ctx, s.Repo, r); e != nil {
			return false, e
		}
	}
	if job.Target.Collection == colReflections && checkReflection(ctx, s.Repo, r) != nil {
		// A reflection cites exact revisions of its run and evaluation, so a
		// denial now is a denial on every retry: settle the job instead of
		// spending its attempts and leaving it failed.
		return true, ErrDenied
	}
	content := recordContent(r)
	if r.Sensitivity == "restricted" || !safeTransfer(content) {
		return true, ErrDenied // never embeddable; retrying only piles up failed jobs
	}
	if embeddingCurrent(s.Embedder, r, content) {
		return true, nil
	}
	sources, embeddable, e := embedTransferSources(ctx, s.Repo, job.Target.Collection, r)
	if e != nil {
		return false, e
	}
	if !embeddable {
		return true, nil
	}
	embedded, e := s.embedDocument(ctx, workerToken, r, content, sources)
	if e != nil {
		return false, e
	}
	e = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		lease, e := tx.Get(ctx, "jobs", job.Scope, job.ID)
		if e != nil {
			return e
		}
		if lease.LeaseToken != job.LeaseToken || !lease.LeaseUntil.After(time.Now()) {
			return ErrConflict
		}
		current, e := tx.Get(ctx, job.Target.Collection, r.Scope, r.ID)
		if e != nil {
			return e
		}
		if !embeddingEligible(job.Target.Collection, current) || current.Revision != job.Target.Revision || recordContent(current) != content {
			return ErrConflict
		}
		if e = embedSourcesLive(ctx, tx, job.Target.Collection, current); e != nil {
			return e
		}
		// Write the lease as well as the target: merely reading a lease in a
		// snapshot transaction cannot conflict with concurrent reclamation.
		previous := lease.Revision
		lease.Revision++
		if e = tx.Replace(ctx, "jobs", lease, previous); e != nil {
			return e
		}
		if job.Target.Collection == colSkillVersions {
			if e = checkActiveSkill(ctx, tx, current); e != nil {
				return e
			}
		}
		if job.Target.Collection == colReflections && checkReflection(ctx, tx, current) != nil {
			return ErrDenied
		}
		current.Embedding = &embedded
		return tx.Replace(ctx, job.Target.Collection, current, current.Revision)
	})
	success := e == nil
	if success {
		job.Revision++
	}
	return success, e
}

func embeddingCurrent(embedder Embedder, r Record, content string) bool {
	return embedder != nil && r.Embedding != nil && r.Embedding.Space == embedder.Space() && r.Embedding.Dimension == VectorDimension && len(r.Embedding.Vector) == VectorDimension && r.Embedding.ContentHash == ContentHash(content)
}

// embedTransferSources returns the evidence whose sensitivity bounds sending
// r to the embedder. A wiki page built from approved memories has no source
// rows of its own: its evidence is those memories' sources. A sourceless page
// that is not served from live memories (or a locked page a person owns) is
// not embeddable. Asking the transfer check for an empty source list refused
// such a page as invalid input on every attempt, so its job always failed.
func embedTransferSources(ctx context.Context, tx Tx, col string, r Record) ([]SourceRef, bool, error) {
	if col != colWikiPages || len(r.Sources) > 0 {
		return r.Sources, true, nil
	}
	p := wikiPageOf(r)
	if p == nil || p.Locked || len(p.MemoryIDs) == 0 {
		return nil, false, nil
	}
	var out []SourceRef
	seen := map[string]bool{}
	for _, id := range p.MemoryIDs {
		m, err := tx.Get(ctx, colMemories, r.Scope, id)
		if errors.Is(err, ErrNotFound) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		if !live(m) || m.ContentErased || len(m.Sources) == 0 {
			return nil, false, nil
		}
		for _, ref := range m.Sources {
			if !seen[ref.SourceID] {
				seen[ref.SourceID] = true
				out = append(out, ref)
			}
		}
	}
	if len(out) > 64 { // more than one transfer check reads; the page stays unembedded
		return nil, false, nil
	}
	return out, true, nil
}

// indexAction is the grant only the worker's principal needs: with it a project's records are embedded.
const indexAction = "embed:document"

// embedDocument authorizes the transfer of content, bounded by the
// sensitivity of sources, and embeds it through the metered provider call.
func (s *Service) embedDocument(ctx context.Context, workerToken string, r Record, content string, sources []SourceRef) (Embedding, error) {
	if _, e := s.authorizeTransfer(ctx, workerToken, indexAction, r.Scope, r.ID, r.Sensitivity, "external:embedding", content, sources); e != nil {
		return Embedding{}, e
	}
	if s.Embedder == nil {
		return Embedding{}, ErrDenied
	}
	batch, callErr, e := s.meteredEmbed(ctx, r.Scope, "embedding_document", []string{content}, "document")
	if e = errors.Join(callErr, e); e != nil {
		return Embedding{}, e
	}
	embedded := batch.Items
	if len(embedded) != 1 || len(embedded[0].Vector) != 1024 || embedded[0].Space != s.Embedder.Space() {
		return Embedding{}, ErrInvalid
	}
	embedded[0].ContentHash = ContentHash(content)
	return embedded[0], nil
}

// Approved future memories may be embedded in advance; readers enforce the start
// time. Sources, policy and lease/revision checks still run before publication.
func embeddingEligible(col string, r Record) bool {
	if col == colMemories {
		r.EffectiveAt = nil
	}
	if col == colWikiPages {
		p := wikiPageOf(r)
		return p != nil && p.Reviewed != nil && live(r)
	}
	if col == "memory_candidates" { // provisional recall: only while it waits for review
		return searchableLive(r, col, "", time.Now(), nil)
	}
	if col == "sources" { // only the conversation lane embeds sources
		return conversationSource(col, r) && live(r)
	}
	// An unverified reflection is never recalled, so it is never embedded:
	// its job finishes at once instead of failing after every attempt.
	if col == colReflections && !reflectionEligible(r) {
		return false
	}
	return live(r)
}

// embedSourcesLive: a wiki page a person wrote, or one built from memories,
// may have no source rows; every other embedded record must cite live sources.
func embedSourcesLive(ctx context.Context, tx Tx, col string, r Record) error {
	if col == colWikiPages && len(r.Sources) == 0 || col == "sources" { // a source is its own evidence
		return nil
	}
	return checkSources(ctx, tx, r)
}

func (s *Service) repairStaleEmbedding(ctx context.Context, job *Record, r Record) (bool, error) {
	// A metadata revision can win the race with the original approval job.
	// Do not embed stale text; queue the currently eligible memory separately.
	if job.Target.Collection == colMemories && r.Revision > job.Target.Revision && s.Embedder != nil && !embeddingCurrent(s.Embedder, r, recordContent(r)) {
		if repair, ok := s.Repo.(interface {
			EnqueueMemoryReindex(context.Context, string, Scope, string) (int, error)
		}); ok {
			_, err := repair.EnqueueMemoryReindex(ctx, s.Embedder.Space(), r.Scope, r.ID)
			if err != nil && !errors.Is(err, ErrDenied) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrInvalid) {
				return false, err
			}
		}
	}
	return true, nil
}
