package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

const pgTextSearchExpression = `to_tsvector('simple', COALESCE(doc->>'text','') || ' ' || COALESCE(doc->>'summary','') || ' ' || COALESCE((doc->'keywords')::text,''))`

// Keep the original expression (and its expression index) intact. Pending rows
// additionally match descriptive context until the normalized backfill finishes.
const pgContextSearchExpression = `to_tsvector('simple', COALESCE(doc->'memory_context'->>'applicability','') || ' ' || COALESCE(doc->'memory_context'->>'uncertainty','') || ' ' || COALESCE(doc->'memory_context'->>'valid_from',''))`

// pgSearchVector is what the fts lane matches and ranks: the normalized
// search_tokens (see search_tokens.go), or the legacy expression for a row the
// backfill has not reached yet. A backfilled row reads search_tokens as it is:
// concatenating it with an empty tsvector gave the same value but copied it for
// every query term of every candidate row.
const pgSearchVector = `(CASE WHEN search_context_indexed AND search_tokens IS NOT NULL THEN search_tokens ELSE COALESCE(search_tokens, ` + pgTextSearchExpression + `) || ` + pgContextSearchExpression + ` END)`

// pgSearchMatch retrieves OR matches but requires two distinct matches for queries
// with at least three normalized terms. Rows not yet backfilled
// are matched through the legacy expression index with the same terms.
// The terms arrive as text[] and are cast to tsquery[] once per statement; a
// per-row q::tsquery parsed every term again for every candidate row.
const pgSearchMatch = `(search_tokens @@ $%d::tsquery OR (search_tokens IS NULL AND ` + pgTextSearchExpression + ` @@ $%d::tsquery) OR ((search_tokens IS NULL OR (` + searchContextPending + `)) AND ` + pgContextSearchExpression + ` @@ $%d::tsquery)) AND cardinality($%d::text[]) > 0 AND (SELECT count(*) FROM unnest($%d::text[]::tsquery[]) q WHERE ` + pgSearchVector + ` @@ q) >= CASE WHEN cardinality($%d::text[]) >= 3 THEN 2 ELSE 1 END`

// pgSearchRanks are the keyword lane's rank columns: how many distinct query
// terms a row contains, then the cover-density rank the lane used before.
// pgSearchOrder sorts by them, then by recency.
func pgSearchRanks(queryParam, termsParam int) string {
	return fmt.Sprintf("(SELECT count(*) FROM unnest($%d::text[]::tsquery[]) q WHERE %s @@ q) AS rank_terms,ts_rank_cd(%s,$%d::tsquery) AS rank_cover",
		termsParam, pgSearchVector, pgSearchVector, queryParam)
}

const pgSearchOrder = "rank_terms DESC,rank_cover DESC,updated_at DESC,id ASC"

// pgMatchedWindow is how many ranked matches per wanted row selectMatchedRecords
// reads before the doc filters; see there.
const pgMatchedWindow = 4

// selectRecords keeps the tenant fence in one place. The caller's predicates
// start at $6; this makes it difficult to accidentally omit a scope field.
func (p *Postgres) selectRecords(ctx context.Context, collection string, scope Scope, where string, args []any, order string, limit int) ([]Record, error) {
	if err := checkScope(scope); err != nil || collection == "" || limit <= 0 {
		return nil, ErrInvalid
	}
	query := "SELECT payload FROM memory_records WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=$5"
	if where != "" {
		query += " AND (" + where + ")"
	}
	if order == "" {
		order = "updated_at DESC, id ASC"
	}
	out, _, err := p.queryRecords(ctx, collection, scope, query+" ORDER BY "+order, args, limit)
	return out, err
}

// selectMatchedRecords is selectRecords for the keyword lane: match is the lane's
// term predicate (it reads search_tokens), where the lifecycle and criteria
// filters, which read doc, and the rows come in pgSearchOrder over ranks.
//
// Each doc->... on the stored column fetches and decompresses the whole toasted
// document again, and PostgreSQL ran those filters on every row of the scope
// before the term match, several times per row. Here the match and the ranks run
// first, under the tenant fence and RLS, and the filters only after them:
//
//   - The window query takes the pgMatchedWindow*limit best ranked matches and
//     evaluates where on those alone. Because the order is total (it ends in id)
//     and where holds or fails for each row on its own, the first limit rows that
//     pass are the same rows, in the same order, as filtering first would give.
//   - If the window was full and fewer than limit rows passed, rows past the
//     window could still qualify, so the full query runs: every match, with doc
//     read once per row (doc #> '{}' is doc itself as one detoasted value) and
//     OFFSET 0 keeping PostgreSQL from moving the filters back below the match.
func (p *Postgres) selectMatchedRecords(ctx context.Context, collection string, scope Scope, match, where string, args []any, ranks string, limit int) ([]Record, error) {
	if err := checkScope(scope); err != nil || collection == "" || limit <= 0 || match == "" {
		return nil, ErrInvalid
	}
	if where == "" {
		where = "true"
	}
	fence := " FROM memory_records WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=$5 AND (" + match + ")"
	window := limit * pgMatchedWindow
	query := "SELECT CASE WHEN (" + where + ") THEN payload END FROM (SELECT payload,doc,updated_at,id," + ranks + fence +
		" ORDER BY " + pgSearchOrder + " LIMIT " + fmt.Sprint(window) + ") memory_records ORDER BY " + pgSearchOrder
	out, n, err := p.queryRecords(ctx, collection, scope, query, args, window)
	if err != nil || len(out) >= limit || n < window {
		return out[:min(len(out), limit)], err
	}
	query = "SELECT payload FROM (SELECT payload,updated_at,id,doc #> '{}' AS doc," + ranks + fence + " OFFSET 0) memory_records WHERE (" + where + ") ORDER BY " + pgSearchOrder
	out, _, err = p.queryRecords(ctx, collection, scope, query, args, limit)
	return out, err
}

// queryRecords runs query with the scope as $1-$5, args from $6 and limit after
// them, and decodes each payload; a NULL payload is a row the query declined. n
// counts every row returned.
func (p *Postgres) queryRecords(ctx context.Context, collection string, scope Scope, query string, args []any, limit int) (out []Record, n int, err error) {
	query += " LIMIT $" + fmt.Sprint(len(args)+6)
	params := []any{collection, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID}
	params = append(params, args...)
	params = append(params, limit)
	rows, err := p.q().Query(ctx, query, params...)
	if err != nil {
		return nil, 0, pgErr(err)
	}
	defer rows.Close()
	out = []Record{}
	for rows.Next() {
		n++
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, 0, ErrUnavailable
		}
		if payload == nil {
			continue
		}
		rec, err := p.decode(ctx, payload)
		if err != nil {
			return nil, 0, ErrUnavailable
		}
		if rec.ID == "" || !sameScope(rec.Scope, scope) {
			continue
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, pgErr(err)
	}
	return out, n, nil
}

func pgSearchState(criteria SearchCriteria, now time.Time, start int) (string, []any) {
	statuses := []string{statusActive}
	if criteria.history {
		statuses = memorySearchStatuses
	}
	if criteria.Filters != nil && len(criteria.Filters.Statuses) > 0 {
		statuses = criteria.Filters.Statuses
	}
	if criteria.pending {
		statuses = []string{"candidate"}
	}
	// Quarantined rows are dropped in SQL so they cannot spend the LIMIT.
	parts := []string{fmt.Sprintf("doc->>'status' = ANY($%d::text[])", start), "COALESCE((doc->>'privacy_quarantined')::boolean,false)=false"}
	args := []any{statuses}
	if criteria.history {
		parts = append(parts, "COALESCE((doc->>'content_erased')::boolean,false)=false", "NULLIF(doc->>'approved_by','') IS NOT NULL")
	} else {
		parts = append(parts, fmt.Sprintf("(doc->'effective_at' IS NULL OR (doc->'effective_at'->>'$date')::timestamptz <= $%d)", start+1), fmt.Sprintf("(doc->'expires_at' IS NULL OR (doc->'expires_at'->>'$date')::timestamptz > $%d)", start+2))
		args = append(args, now, now)
	}
	return strings.Join(parts, " AND "), args
}

// pgTagsMatch is tagsMatch in SQL, keyed by mode.
var pgTagsMatch = map[string]string{
	"":           "doc->'tags' ?| $%d::text[]",
	"any_strict": "doc->'tags' ?| $%d::text[]",
	"all_strict": "doc->'tags' ?& $%d::text[]",
	"any":        "(COALESCE(doc->'tags','null'::jsonb) IN ('[]'::jsonb,'null'::jsonb) OR doc->'tags' ?| $%d::text[])",
	"all":        "(COALESCE(doc->'tags','null'::jsonb) IN ('[]'::jsonb,'null'::jsonb) OR doc->'tags' ?& $%d::text[])",
	"exact":      "(doc->'tags' ?& $%[1]d::text[] AND doc->'tags' <@ to_jsonb($%[1]d::text[]))",
}

// For a query about user labels, capture metadata alone counts as unlabelled.
func pgTagsClause(mode string, want []string) string {
	if !labelOnlyInclusive(mode, want) {
		return pgTagsMatch[mode]
	}
	const noLabels = `NOT EXISTS (SELECT 1 FROM jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(doc->'tags')='array' THEN doc->'tags' ELSE '[]'::jsonb END
    ) AS t(v) WHERE t.v <> '' AND t.v !~ '^(capture$|session:|event_id:|event:|trace:|basis:|sys:)')`
	return "(" + pgTagsMatch[mode+"_strict"] + " OR " + noLabels + ")"
}

// pgTagTests is TagTest.holds in SQL for tests joined by op, binding each leaf's tags at *next.
func pgTagTests(tests []TagTest, op string, next *int, args *[]any) string {
	sql := make([]string, len(tests))
	for i, t := range tests {
		switch {
		case len(t.And) > 0:
			sql[i] = pgTagTests(t.And, " AND ", next, args)
		case len(t.Or) > 0:
			sql[i] = pgTagTests(t.Or, " OR ", next, args)
		case t.Meta != nil:
			sql[i] = pgMetaTest(*t.Meta, next, args)
		default:
			// COALESCE: a NULL from untagged rows must negate like Go's false does.
			sql[i] = fmt.Sprintf("COALESCE(("+pgTagsClause(t.Match, t.Tags)+"), false)", *next)
			*args = append(*args, t.Tags)
			*next++
		}
		if t.Not {
			sql[i] = "NOT " + sql[i]
		}
	}
	return "(" + strings.Join(sql, op) + ")"
}

// pgMetaTest is MetaTest.holds in SQL: some meta:<key>=<value> tag whose value passes the op.
func pgMetaTest(m MetaTest, next *int, args *[]any) string {
	prefix, value := *next, *next+1
	*args = append(*args, m.prefix())
	*next++
	got := fmt.Sprintf("substr(t.v, length($%d::text)+1)", prefix)
	cond := ""
	switch m.Op {
	case "exists":
	case "in":
		cond = fmt.Sprintf(" AND %s = ANY($%d::text[])", got, value)
		*args = append(*args, m.Values)
		*next++
	default:
		cond = " AND " + pgMetaCompare(m, got, fmt.Sprintf("$%d::text", value))
		*args = append(*args, m.Value)
		*next++
	}
	return fmt.Sprintf("EXISTS (SELECT 1 FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(doc->'tags')='array' THEN doc->'tags' ELSE '[]'::jsonb END) AS t(v) WHERE starts_with(t.v, $%d::text)%s)", prefix, cond)
}

func pgMetaCompare(m MetaTest, got, want string) string {
	switch m.Op {
	case "", "eq":
		return got + " = " + want
	case "ne":
		return got + " <> " + want
	case "contains":
		return "strpos(" + got + ", " + want + ") > 0"
	}
	sign := map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[m.Op]
	if metaDecimal.MatchString(m.Value) {
		// CASE: the cast must not run on a value the pattern rejected.
		return "(CASE WHEN " + got + " ~ '" + metaDecimalPattern + "' THEN " + got + "::numeric " + sign + " " + want + "::numeric ELSE false END)"
	}
	return got + ` COLLATE "C" ` + sign + " " + want
}

func pgCriteria(criteria SearchCriteria, start int) (string, []any) {
	parts := []string{}
	args := []any{}
	next := start
	add := func(sql string, value any) {
		parts = append(parts, fmt.Sprintf(sql, next))
		args = append(args, value)
		next++
	}
	if criteria.literalPhrase != nil {
		add("(doc->>'text' ~* $%[1]d OR doc->>'summary' ~* $%[1]d)", criteria.literalPhrase.postgres)
	}
	if len(criteria.Kinds) > 0 {
		add("doc->>'kind' = ANY($%d::text[])", criteria.Kinds)
	}
	// the same rule as reachVisible, so other projects' memories never spend the LIMIT.
	add("(doc->>'reach' IS DISTINCT FROM 'project' OR ($%[1]d <> '' AND doc->>'reach_project' = $%[1]d))", criteria.ProjectKey)
	if f := criteria.Filters; f != nil {
		if len(f.Tags) > 0 {
			add(pgTagsClause(f.TagsMatch, f.Tags), f.Tags)
		}
		for _, group := range f.TagGroups {
			parts = append(parts, pgTagTests(group, " OR ", &next, &args))
		}
		if len(f.CreatedBy) > 0 {
			add("doc->>'created_by' = ANY($%d::text[])", f.CreatedBy)
		}
		if len(f.SavedFrom) > 0 {
			add(pgSavedFromMatch, f.SavedFrom)
		}
		if len(f.GeneratorModels) > 0 {
			add("doc->'generator'->>'model' = ANY($%d::text[])", f.GeneratorModels)
		}
		if f.CreatedFrom != nil {
			add("(doc->'created_at'->>'$date')::timestamptz >= $%d", *f.CreatedFrom)
		}
		if f.CreatedTo != nil {
			add("(doc->'created_at'->>'$date')::timestamptz < $%d", *f.CreatedTo)
		}
		if f.UpdatedFrom != nil {
			add("(doc->'updated_at'->>'$date')::timestamptz >= $%d", *f.UpdatedFrom)
		}
		if f.UpdatedTo != nil {
			add("(doc->'updated_at'->>'$date')::timestamptz < $%d", *f.UpdatedTo)
		}
		// File digests are rechecked after BSON decode; JSON containment handles
		// both artifact and source spans without trusting an unverified hit.
		if len(f.FileDigests) > 0 {
			parts = append(parts, fmt.Sprintf("(doc->'artifact'->>'digest' = ANY($%d::text[]) OR EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(doc->'sources','[]')) s WHERE s->'span'->>'content_hash' = ANY($%d::text[])))", next, next+1))
			args = append(args, f.FileDigests, f.FileDigests)
			next += 2
		}
	}
	return strings.Join(parts, " AND "), args
}

func pgSearchWhere(criteria SearchCriteria, collection string, now time.Time, extra string, args []any) (string, []any) {
	filters, match, crit, params := pgSearchParts(criteria, collection, now, extra, args)
	return strings.Join(slices.DeleteFunc(append(filters, match, crit), func(s string) bool { return s == "" }), " AND "), params
}

// pgSearchSplit is pgSearchWhere with the lane's own match (extra, formatted)
// kept apart from the lifecycle and criteria filters, for selectMatchedRecords.
// The placeholders are numbered exactly as pgSearchWhere numbers them.
func pgSearchSplit(criteria SearchCriteria, collection string, now time.Time, extra string, args []any) (where, match string, params []any) {
	filters, match, crit, params := pgSearchParts(criteria, collection, now, extra, args)
	return strings.Join(slices.DeleteFunc(append(filters, crit), func(s string) bool { return s == "" }), " AND "), match, params
}

func pgSearchParts(criteria SearchCriteria, collection string, now time.Time, extra string, args []any) (parts []string, match, crit string, params []any) {
	state, stateArgs := pgSearchState(criteria, now, 6)
	// state placeholders are relative to the selectRecords predicate ($6).
	parts = []string{state}
	params = append([]any{}, stateArgs...)
	if collection == colMemories && !criteria.history || collection == colObservations {
		// The service rechecks these conditions, but rejecting only after LIMIT
		// lets stale active rows displace approved, unerased memories in every
		// lane (and in the vector lane's nearest-neighbour cutoff).
		parts = append(parts, "COALESCE((doc->>'content_erased')::boolean,false)=false", "NULLIF(doc->>'approved_by','') IS NOT NULL")
	}
	if collection == "memory_candidates" || collection == "sources" {
		parts = append(parts, "COALESCE((doc->>'content_erased')::boolean,false)=false")
	}
	// Side lanes cannot return restricted sources/candidates, or conflicted
	// candidates. Apply exactly those caller checks before any lane LIMIT so
	// inaccessible rows cannot starve eligible results. Main recall is unchanged.
	conversation := collection == "sources" && slices.Equal(criteria.Kinds, []string{conversationSourceKind})
	pending := collection == "memory_candidates" && criteria.pending
	if conversation || pending {
		parts = append(parts, "COALESCE(doc->>'sensitivity','')<>'restricted'")
	}
	if pending {
		parts = append(parts, "COALESCE(doc->>'conflict_id','')=''")
	}
	if collection == colReflections {
		parts = append(parts, "COALESCE((doc->'reflection'->>'verified')::boolean,false)=true", "COALESCE((doc->'reflection'->>'secret_checked')::boolean,false)=true")
	}
	if extra != "" {
		start := 6 + len(params)
		values := make([]any, strings.Count(extra, "%d"))
		for i := range values {
			values[i] = start + i
		}
		match = fmt.Sprintf(extra, values...)
		params = append(params, args...)
	}
	crit, critArgs := pgCriteria(criteria, 6+len(params))
	params = append(params, critArgs...)
	return parts, match, crit, params
}

func (p *Postgres) Search(ctx context.Context, scope Scope, query string, vector []float64, space string, limit int, modes ...string) ([][]Hit, error) {
	if err := checkScope(scope); err != nil || (len(vector) > 0 && (space == "" || len(vector) != VectorDimension)) || !validSearchModes(modes) {
		return nil, ErrInvalid
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	return p.searchCollections(ctx, []string{colMemories}, scope, query, vector, space, limit, SearchCriteria{}, modes...)
}

func (p *Postgres) SearchCollection(ctx context.Context, collection string, in SearchInput, vector []float64, space string) ([][]Hit, error) {
	pending := collection == "memory_candidates" // the provisional lane over candidates waiting for review
	turns := collection == "sources" && slices.Equal(in.Kinds, []string{conversationSourceKind})
	if !pending && !turns && !slices.Contains(searchableCollections, collection) || in.IncludeInactive && collection != colMemories {
		return nil, ErrInvalid
	}
	if err := checkScope(in.Scope); err != nil || !validSearchModes(in.Modes) {
		return nil, ErrInvalid
	}
	if len(vector) > 0 && (space == "" || len(vector) != VectorDimension) {
		return nil, ErrInvalid
	}
	c, err := normalizeSearchCriteria(in.SearchCriteria)
	if err != nil {
		return nil, err
	}
	c.history, c.pending, c.listing = in.IncludeInactive, pending, aggregateIntent(in.Query)
	if in.Limit <= 0 {
		in.Limit = defaultSearchLimit
	}
	return p.searchCollections(ctx, []string{collection}, in.Scope, in.Query, vector, space, in.Limit, c, in.Modes...)
}

func (p *Postgres) searchCollections(ctx context.Context, collections []string, scope Scope, query string, vector []float64, space string, limit int, criteria SearchCriteria, modes ...string) ([][]Hit, error) {
	now := time.Now().UTC()
	out := make([][]Hit, 3)
	names := searchQueryNames(query)
	lexicalOnly := !searchModeEnabled(modes, "vector") || len(vector) == 0
	for _, collection := range collections {
		criteria := criteria
		criteria.nameTerms = nil
		// Skill routing offers a skill only the meaning lane found when it is a close match, so a
		// named tool ("postgres 테이블에 …") must reach it through the keyword lane as well.
		if lexicalOnly || collection == colSkillVersions {
			criteria.nameTerms = names
		}
		// The lanes are independent reads: outside a transaction each takes its own
		// pooled connection and they run side by side. A transaction owns one
		// connection, so there they stay in order.
		var g errgroup.Group
		if p.tx != nil {
			g.SetLimit(1)
		}
		rows := make([][]Hit, 3)
		lane := func(i int, terms []string, name, vec, vecSpace string) {
			g.Go(func() (err error) {
				rows[i], err = p.pgLane(ctx, collection, scope, criteria, now, terms, name, vec, vecSpace, limit)
				return err
			})
		}
		if searchModeEnabled(modes, "exact") {
			lane(0, exactQueryKeywords(query), "exact", "", "")
		}
		words := query
		if criteria.literalPhrase != nil {
			words = criteria.literalPhrase.words
		}
		if terms := criteria.topicTerms(words); searchModeEnabled(modes, "fts") && (len(terms) > 0 || criteria.literalPhrase != nil) {
			lane(1, terms, "fts", "", "")
		}
		if searchModeEnabled(modes, "vector") && len(vector) > 0 {
			lane(2, nil, "vector", vectorSQL(vector), space)
		}
		if err := g.Wait(); err != nil {
			return nil, err
		}
		for i := range out {
			out[i] = append(out[i], rows[i]...)
		}
	}
	return out, nil
}

// vectorRelativeCut keeps a vector match only while its similarity stays within 93% of the
// best match for the same query (Letta's bootstrap cut): the nearest neighbours of an
// unrelated question are all far, and the tail of a related one drifts off topic.
const vectorRelativeCut = 0.93

// vectorKeepNearest matches always pass the relative cut (maxDistance still applies): a detailed
// request often has one memory clearly closest and the next relevant one just behind it
// (e.g. a worktree rule lost to a GitHub-flow memory on a "make a branch and commit" task).
const vectorKeepNearest = 3

// pgVectorCut is the condition a vector-lane candidate (CTE c, distance d) must meet: no farther
// than maxDistance and within vectorRelativeCut of the best visible match, or among the
// vectorKeepNearest closest. The candidates are the nearest rows under the full tenant, RLS and
// lane predicate in distance order, so their first vectorKeepNearest are the nearest visible
// matches, and because the cut only bounds the distance, the rows that pass are a prefix of them.
// keepNearest lets the vectorKeepNearest closest pass maxDistance too: a request that needs a
// skill seldom reads like the skill's text, so a small catalog's nearest few stay candidates
// and only the service's VectorMatch says which are close.
// listing drops the relative cut: the members of a list each sit a little farther from the
// question than its best match, so only maxDistance bounds them.
// maxDistance 0 disables the cut.
func pgVectorCut(maxDistance float64, keepNearest, listing bool) string {
	if maxDistance <= 0 {
		return "true"
	}
	if listing && !keepNearest {
		return fmt.Sprintf("d <= %g", maxDistance)
	}
	nearest := fmt.Sprintf("(SELECT d FROM c ORDER BY d LIMIT %d) nearest", vectorKeepNearest)
	bound := fmt.Sprintf("LEAST(%g, (SELECT GREATEST(1-%g*(1-min(d)), max(d)) FROM %s))", maxDistance, vectorRelativeCut, nearest)
	if keepNearest {
		bound = fmt.Sprintf("(SELECT GREATEST(LEAST(%g, 1-%g*(1-min(d))), max(d)) FROM %s)", maxDistance, vectorRelativeCut, nearest)
	}
	return "d <= " + bound
}

func vectorSQL(vector []float64) string {
	vals := make([]string, len(vector))
	for i, v := range vector {
		vals[i] = fmt.Sprintf("%g", v)
	}
	return "[" + strings.Join(vals, ",") + "]"
}

func (p *Postgres) pgLane(ctx context.Context, collection string, scope Scope, criteria SearchCriteria, now time.Time, terms []string, lane, vector, space string, limit int) (hits []Hit, err error) {
	ctx, sp := startSpan(ctx, "search.lane."+lane)
	sp.set("arkism.collection", collection)
	defer func() { sp.end(err) }()
	clockLane := lane
	if lane == "fts" {
		clockLane = "keyword" // the name explain gives this lane
	}
	defer laneClockOf(ctx).since(clockLane, time.Now())
	if lane == "exact" && len(terms) == 0 {
		return nil, nil
	}
	rows, err := p.pgLaneRows(ctx, collection, scope, criteria, now, terms, lane, vector, space, limit)
	partial := err == nil && len(rows) == 0 && ftsNameFallback(lane, criteria, terms)
	if partial {
		rows, err = p.pgLaneRows(ctx, collection, scope, criteria, now, criteria.nameTerms, lane, vector, space, limit)
	}
	if err != nil {
		return nil, err
	}
	parents, err := p.pgSearchParents(ctx, collection, scope, rows)
	if err != nil {
		return nil, err
	}
	hits = p.pgLaneHits(rows, parents, collection, criteria, now, lane, space, limit)
	for i := range hits {
		hits[i].partialKeyword = partial
	}
	return hits, nil
}

// ftsNameFallback says whether a keyword lane that found nothing retries with the names the
// question holds (searchQueryNames) alone. searchCollections offers names without the meaning
// lane, where a question whose other words the memory says in another language ("When are
// Atlas deployments scheduled?" for "Atlas 배포는 매주 화요일 …") otherwise misses the
// two-concept rule and returns nothing, and to skill routing. Beside the meaning lane, memory
// recall keeps the rule. Generic words never qualify, so they still cannot fill the window.
func ftsNameFallback(lane string, criteria SearchCriteria, terms []string) bool {
	return lane == "fts" && len(criteria.nameTerms) > 0 && criteria.literalPhrase == nil && len(searchQueryConcepts(terms)) >= 3
}

// pgLaneRows reads one lane's candidate rows.
func (p *Postgres) pgLaneRows(ctx context.Context, collection string, scope Scope, criteria SearchCriteria, now time.Time, terms []string, lane, vector, space string, limit int) ([]Record, error) {
	extra, args := "", []any{}
	if lane == "exact" {
		extra = "doc->'keywords_lower' ?| $%d::text[]"
		args = append(args, terms)
	}
	if lane == "fts" && len(terms) > 0 {
		// Long queries need two distinct terms; a single generic word must not
		// fill the finite candidate window. Exact/vector/relation lanes stay independent.
		concepts := searchQueryConcepts(terms)
		q := strings.Join(concepts, " | ")
		extra = pgSearchMatch
		args = append(args, q, q, q, concepts, concepts, concepts)
		if topics := searchQueryTopics(terms); len(topics) > 0 {
			// Filter before the candidate LIMIT. Use the same vector as the
			// ordinary match, including pending context and legacy rows.
			// With several subject concepts, one ambiguous word ("대기" as
			// atmosphere versus waiting, for example) is still insufficient.
			minimum := 1
			if len(topics) >= 3 {
				minimum = 2
			}
			extra += fmt.Sprintf(" AND (SELECT count(*) FROM unnest($%%d::text[]::tsquery[]) topic WHERE %s @@ topic) >= %d", pgSearchVector, minimum)
			args = append(args, topics)
		}
	}
	if lane == "vector" {
		return p.pgVectorLaneRows(ctx, collection, scope, criteria, now, vector, space, limit)
	}
	_, stateParams := pgSearchState(criteria, now, 6)
	termParam := 6 + len(stateParams)
	if lane == "fts" && len(terms) > 0 {
		// The match reads search_tokens through its GIN index; the doc filters
		// and the rank run over the matching rows only.
		where, match, params := pgSearchSplit(criteria, collection, now, extra, args)
		return p.selectMatchedRecords(ctx, collection, scope, match, where, params, pgSearchRanks(termParam, termParam+3), max(limit*3, limit))
	}
	where, params := pgSearchWhere(criteria, collection, now, extra, args)
	order := "updated_at DESC, id ASC"
	if lane == "exact" {
		order = fmt.Sprintf("(SELECT count(DISTINCT k) FROM jsonb_array_elements_text(doc->'keywords_lower') k WHERE k=ANY($%d::text[])) DESC,updated_at DESC,id ASC", termParam)
	}
	return p.selectRecords(ctx, collection, scope, where, params, order, max(limit*3, limit))
}

// pgLaneHits keeps the live candidates that match, up to limit.
func (p *Postgres) pgLaneHits(rows []Record, parents map[string]Record, collection string, criteria SearchCriteria, now time.Time, lane, space string, limit int) []Hit {
	hits := []Hit{}
	for _, r := range rows {
		var parent *Record
		if x, ok := parents[r.SkillID]; ok {
			parent = &x
		}
		if !criteria.matchesRecord(r) || !searchableLive(r, collection, space, now, parent, criteria.history) {
			continue
		}
		hit := searchHit(r, collection, map[string]string{"exact": reasonExactKeyword, "fts": reasonTextSearch, "vector": reasonVector}[lane])
		if lane == "vector" {
			hit.vectorDistanceLimit = p.vectorMaxDistance
		}
		hits = append(hits, hit)
		if len(hits) == limit {
			break
		}
	}
	return hits
}

// SearchRelatedMemories uses the anchor's immutable references as a store-side
// filter, then repeats relationMatches after decoding. The second check keeps
// malformed JSON and stale relation snapshots out of the result.
func (p *Postgres) SearchRelatedMemories(ctx context.Context, in SearchInput, anchor Record) ([]Hit, error) {
	if !validRelatedMemorySearch(in, anchor) {
		return nil, ErrInvalid
	}
	criteria, err := normalizeSearchCriteria(in.SearchCriteria)
	if err != nil {
		return nil, err
	}
	criteria.history = in.IncludeInactive
	refs, err := relationReferences(in.RelatedTo.Collection, anchor)
	if err != nil {
		return nil, err
	}
	extra, args := "", []any{}
	if in.RelatedTo.Collection == "sources" {
		extra = "EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(doc->'sources','[]')) s WHERE s->>'source_id'=$%d)"
		args = append(args, anchor.ID)
	} else {
		if len(refs) == 0 {
			return []Hit{}, nil
		}
		parts := make([]string, 0, len(refs))
		for range refs {
			parts = append(parts, "(id=$%d AND (doc->>'revision')::bigint=$%d)")
		}
		extra = "(" + strings.Join(parts, " OR ") + ")"
		for _, ref := range refs {
			args = append(args, ref.ID, ref.Revision)
		}
	}
	// historySearchable runs in SQL too, so the LIMIT is not spent on rows it would drop.
	extra = "COALESCE((doc->>'content_erased')::boolean,false)=false AND COALESCE((doc->>'privacy_quarantined')::boolean,false)=false AND NULLIF(doc->>'approved_by','') IS NOT NULL AND " + extra
	where, params := pgSearchWhere(criteria, colMemories, time.Now().UTC(), extra, args)
	rows, err := p.selectRecords(ctx, colMemories, in.Scope, where, params, "updated_at DESC, id ASC", in.Limit)
	if err != nil {
		return nil, err
	}
	out := make([]Hit, 0, len(rows))
	for _, r := range rows {
		if !historySearchable(r) || (!criteria.history && !live(r)) || !criteria.matchesRecord(r) || !relationMatches(in.RelatedTo.Collection, anchor, r) {
			continue
		}
		out = append(out, searchHit(r, colMemories, "relation"))
	}
	return out, nil
}

func validRelatedMemorySearch(in SearchInput, anchor Record) bool {
	return !(checkScope(in.Scope) != nil || !validSearchRelation(in) || in.RelatedTo == nil || anchor.Scope != in.Scope || anchor.ID != in.RelatedTo.ID || anchor.Revision != in.RelatedTo.Revision || in.Limit < 1 || in.Limit > 50)
}

// RankVectors ranks an explicit ID allowlist that scope, binding, lifecycle and
// trust filters already produced. Similarity never widens that set: the query
// keeps the tenant fence, matches the exact embedding space and dimension, and
// returns only rows whose vector is present.
func (p *Postgres) RankVectors(ctx context.Context, scope Scope, collection string, ids []string, vector []float64, space string, limit int) ([]VectorRank, error) {
	if err := checkScope(scope); err != nil || collection == "" || space == "" || len(vector) != VectorDimension || limit <= 0 || len(ids) == 0 || len(ids) > knowledgeCandidateLimit {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT id, embedding <=> $7::vector FROM memory_records
WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=$5 AND id=ANY($6::text[])
AND embedding IS NOT NULL AND embedding_space=$8 AND embedding_dimension=$9
ORDER BY embedding <=> $7::vector ASC, id ASC LIMIT $10`,
		collection, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, ids, vectorSQL(vector), space, VectorDimension, limit)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	out := make([]VectorRank, 0, limit)
	for rows.Next() {
		var rank VectorRank
		if err := rows.Scan(&rank.ID, &rank.Distance); err != nil {
			return nil, ErrUnavailable
		}
		if !allowed[rank.ID] {
			return nil, ErrConflict
		}
		out = append(out, rank)
	}
	if rows.Err() != nil {
		return nil, ErrUnavailable
	}
	return out, nil
}

const knowledgeVectorIndex = "memory_records_knowledge_embedding"

// InitSemanticIndex adds the pgvector ANN index for knowledge chunks only. It
// is a separate opt-in so that enabling semantic retrieval cannot silently
// change the plan of any other collection's vector lane, and so that the
// benchmark can measure build time and size with and without it.
func (p *Postgres) InitSemanticIndex(ctx context.Context, enable bool) error {
	statement := `DROP INDEX IF EXISTS ` + knowledgeVectorIndex
	if enable {
		statement = `CREATE INDEX IF NOT EXISTS ` + knowledgeVectorIndex + ` ON memory_records USING hnsw (embedding extensions.vector_cosine_ops) WHERE collection='` + colKnowledgeChunks + `'`
	}
	if _, err := p.q().Exec(ctx, statement); err != nil {
		return ErrUnavailable
	}
	return nil
}

// Fetch parent lifecycle state once for the whole result lane.
func (p *Postgres) pgSearchParents(ctx context.Context, collection string, scope Scope, rows []Record) (map[string]Record, error) {
	parents := map[string]Record{}
	if collection == colSkillVersions {
		ids := make([]string, 0, len(rows))
		seen := map[string]bool{}
		for _, r := range rows {
			if r.SkillID != "" && !seen[r.SkillID] {
				ids = append(ids, r.SkillID)
				seen[r.SkillID] = true
			}
		}
		if len(ids) > 0 {
			ps, err := p.selectRecords(ctx, colSkills, scope, "id=ANY($6::text[])", []any{ids}, "id ASC", len(ids))
			if err != nil {
				return nil, err
			}
			for _, parent := range ps {
				parents[parent.ID] = parent
			}
		}
	}
	return parents, nil
}
