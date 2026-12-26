package memory

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"
)

func (s *Service) QueryMemoryCatalog(ctx context.Context, token string, in CatalogQueryInput, candidates bool) (MemoryCatalogPage, error) {
	out := MemoryCatalogPage{Items: []Record{}, Authority: AuthorityDataOnly, Facets: newCatalogFacets()}
	domain, action := "memories", "read:memories"
	if candidates {
		domain, action = "candidates", reviewAction
	}
	in, err := normalizeCatalog(in, domain)
	if err != nil {
		return out, err
	}
	ctx, actor, err := s.catalogActor(ctx, token, action, in.Scope)
	if err != nil {
		return out, err
	}
	binding := catalogBinding(in, domain, actor.PrincipalID+"/"+actor.Role)
	if _, err = decodeCatalogCursor(in, binding); err != nil {
		return out, err
	}
	levels, err := s.catalogLevels(ctx, in, candidates)
	if err != nil {
		return out, err
	}
	if in.Levels {
		action = "read:memory_list"
		if candidates {
			action = "review:list"
		}
		if ctx, err = s.auditLevels(ctx, in.Scope, actor.PrincipalID, action); err != nil {
			return out, err
		}
	}
	rows, err := s.memoryCatalogRows(ctx, token, in, levels, candidates)
	if err != nil {
		return out, err
	}
	usage, tools, err := s.memoryCatalogMetadata(ctx, token, in, levels)
	if err != nil {
		return out, err
	}
	items := filterMemoryCatalog(rows, in, candidates, usage, tools, &out.Facets)
	sort.SliceStable(items, func(i, j int) bool { return memoryCatalogLess(items[i], items[j], in, usage) })
	out.Total = len(items)
	out.Items, out.NextCursor, err = catalogWindow(items, in, binding)
	return out, err
}

// catalogLevels are the levels a query reads, its scope's own first.
func (s *Service) catalogLevels(ctx context.Context, in CatalogQueryInput, candidates bool) ([]Scope, error) {
	switch {
	case !in.Levels:
		return []Scope{in.Scope}, nil
	case !candidates:
		return s.personLevels(ctx, in.Scope, colMemories, memoryCatalogStatuses(in.State)...)
	case in.State == "all":
		return s.personLevels(ctx, in.Scope, "memory_candidates", "candidate", "conflicted")
	}
	return s.personLevels(ctx, in.Scope, "memory_candidates", in.State)
}

// memoryCatalogStatuses are the memories a list shows; those of the last two lists can be restored.
func memoryCatalogStatuses(state string) []string {
	switch state {
	case "removed": // 지운 기억: deleted by a person
		return []string{"rejected"}
	case memoryArchived: // 보관된 기억: set aside by the dream, or out of use since its end date
		return []string{memoryArchived, "expired"}
	}
	return []string{statusActive}
}

func (s *Service) memoryCatalogRows(ctx context.Context, token string, in CatalogQueryInput, levels []Scope, candidates bool) ([]Record, error) {
	if candidates && in.State == "all" { // all waiting for review; a decided state is asked for by name
		active := in
		active.State = "candidate"
		first, err := s.memoryCatalogRows(ctx, token, active, levels, true)
		if err != nil {
			return nil, err
		}
		active.State = "conflicted"
		second, err := s.memoryCatalogRows(ctx, token, active, levels, true)
		return append(first, second...), err
	}
	all := []Record{}
	err := eachPersonLevel(in.Scope, levels, func(level Scope) error {
		if candidates {
			rows, err := collectCatalogPages(ctx, func(cursor string) ([]Record, string, error) {
				page, err := s.ListCandidates(ctx, token, ReviewInput{omitAdvice: true, Scope: level, Status: in.State, Limit: 100, Cursor: cursor})
				return page.Items, page.NextCursor, err
			})
			all = append(all, rows...)
			return err
		}
		for _, status := range memoryCatalogStatuses(in.State) {
			rows, err := collectCatalogPages(ctx, func(cursor string) ([]Record, string, error) {
				page, err := s.ListMemories(ctx, token, MemoryListInput{Scope: level, Status: status, IncludeInactive: status != statusActive,
					Query: in.Query, TagsAll: in.TagsAll, FoldQuery: true, Limit: 100, Cursor: cursor})
				return page.Items, page.NextCursor, err
			})
			if err != nil {
				return err
			}
			all = append(all, rows...)
		}
		return nil
	})
	return all, err
}

func catalogRepository(row Record) string {
	for _, tag := range row.Tags {
		if strings.HasPrefix(tag, "repo:") {
			return strings.TrimPrefix(tag, "repo:")
		}
	}
	return ""
}
func memoryCatalogState(row Record, in CatalogQueryInput, usage map[string]int, tools *AgentTools) bool {
	if in.State == "provenance" {
		r := row.Review
		return r == nil || r.ReceiptID == "" || r.ActorRole != roleHuman || r.Channel != "explicit_review_api" || r.By != row.ApprovedBy || !slices.Contains([]string{"approve", "edit_approve"}, r.Action)
	}
	if in.State != "idle" {
		return true
	}
	if row.ReviewDueAt != nil { // a person set the day to look again; until then how it is used asks nothing
		return !row.ReviewDueAt.After(time.Now())
	}
	if catalogReportedUnused(row.ID, in, tools) {
		return true
	}

	return usage[row.ID] == 0 && row.Kind != "user" && row.Kind != "procedural" && row.CreatedAt.Before(time.Now().Add(-7*24*time.Hour))
}

// catalogTime is what "recent" and "old" order by: when a memory was saved or, in the lists of deleted
// and archived memories, when it left (for an expired one, its end date).
func catalogTime(row Record, state string) time.Time {
	if state != "removed" && state != memoryArchived {
		return row.CreatedAt
	}
	if row.Removal != nil && !row.Removal.At.IsZero() {
		return row.Removal.At
	}
	if memoryExpired(row) && row.ExpiresAt != nil {
		return *row.ExpiresAt
	}
	return row.UpdatedAt
}
func memoryCatalogLess(a, b Record, in CatalogQueryInput, usage map[string]int) bool {
	if in.Sort == "risk" {
		ar, br := catalogRisk(a), catalogRisk(b)
		if ar != br {
			return ar < br
		}
	}
	if in.Sort == "used" && usage[a.ID] != usage[b.ID] {
		return usage[a.ID] > usage[b.ID]
	}
	at, bt := catalogTime(a, in.State), catalogTime(b, in.State)
	if !at.Equal(bt) {
		if in.Sort == "old" {
			return at.Before(bt)
		}
		return at.After(bt)
	}
	return a.ID < b.ID
}
func catalogRisk(row Record) int {
	if row.Classification == nil {
		return 3
	}
	if rank, ok := candidateRisks[row.Classification.Risk]; ok {
		return rank
	}
	return 3
}

func (s *Service) memoryCatalogMetadata(ctx context.Context, token string, in CatalogQueryInput, levels []Scope) (map[string]int, *AgentTools, error) {
	usage := map[string]int{}
	var tools *AgentTools
	if in.Sort == "used" || in.State == "idle" {
		page, e := s.catalogUsage(ctx, token, in, levels)
		if e != nil {
			return nil, nil, e
		}
		for _, entry := range page.Items {
			usage[entry.MemoryID] = entry.Uses
		}
	}
	if in.State == "idle" {
		var err error
		tools, err = s.catalogTools(ctx, token, in.Scope)
		if err != nil {
			return nil, nil, err
		}
	}
	return usage, tools, nil
}
func filterMemoryCatalog(rows []Record, in CatalogQueryInput, candidates bool, usage map[string]int, tools *AgentTools, facets *CatalogFacets) []Record {
	items := []Record{}
	for _, row := range rows {
		if len(in.IDs) > 0 && !slices.Contains(in.IDs, row.ID) {
			continue
		}
		if !memoryListTextMatches(row, MemoryListInput{Query: in.Query, FoldQuery: true}) || !memoryCatalogState(row, in, usage, tools) {
			continue
		}
		category := memoryCatalogCategory(row)
		facets.States[category]++
		if candidates && row.Classification == nil {
			facets.Unclassified++
		}
		if candidates && in.Category != "" && category != in.Category {
			continue
		}
		facets.Kinds[row.Kind]++
		repo := catalogRepository(row)
		facets.Repositories[repo]++
		if in.Kind != "" && row.Kind != in.Kind || in.Repository != "" && repo != in.Repository && !(in.Repository == "shared" && repo == "") {
			continue
		}
		if !savedFromCatalog(row, in, facets) {
			continue
		}
		items = append(items, row)
	}
	return items
}

// savedFromCatalog counts the row under each agent or app it was saved from, before its own filter so the
// choices stay listed while one is picked, and says whether the row passes that filter.
func savedFromCatalog(row Record, in CatalogQueryInput, facets *CatalogFacets) bool {
	for _, key := range savedFromKeys(row.SavedFrom) {
		if facets.SavedFrom == nil {
			facets.SavedFrom = map[string]int{}
		}
		facets.SavedFrom[key]++
	}
	return in.SavedFrom == "" || savedFromMatches(row.SavedFrom, []string{in.SavedFrom})
}

func catalogReportedUnused(id string, in CatalogQueryInput, tools *AgentTools) bool {
	if tools != nil && tools.MemoryUse != nil && (in.CollectUnused == nil || *in.CollectUnused) && !slices.Contains(in.KeptIDs, id) {
		for _, stat := range tools.MemoryUse.Items {
			if stat.ID == id && stat.Injected >= 3 && stat.Used == 0 {
				return true
			}
		}
	}
	return false
}

func memoryCatalogCategory(row Record) string {
	if row.ConflictID != "" || row.Status == "conflicted" || row.Classification != nil && row.Classification.DupHint != "" {
		return "confusing"
	}
	return "new"
}

// catalogUsageBudget bounds how long usage counts may hold up a list that only sorts by them.
var catalogUsageBudget = 3 * time.Second

// catalogUsage reads usage counts for the catalog. "idle" decides membership by usage, so it must fail
// with them; "used" only orders rows, so a slow or refused summary falls back to newest first instead of
// leaving the whole list loading until the request deadline (#298: memory_usage ran into the 30 s limit).
func (s *Service) catalogUsage(ctx context.Context, token string, in CatalogQueryInput, levels []Scope) (UsageSummaryPage, error) {
	if in.State == "idle" {
		return s.memoryUsageLevels(ctx, token, in.Scope, levels)
	}
	short, cancel := context.WithTimeout(ctx, catalogUsageBudget)
	defer cancel()
	page, e := s.memoryUsageLevels(short, token, in.Scope, levels)
	if e != nil && ctx.Err() == nil && !catalogActorChanged(ctx) {
		return UsageSummaryPage{}, nil
	}
	return page, e
}
