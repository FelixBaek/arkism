package memory

// The profile: a short, structured summary of the user built from active memories, for an
// assistant app to put in its system prompt. It is assembled by fixed rules, with no model call:
//
//	rules        a standing always/never rule (rule:<value> tag), any kind
//	preferences  a memory whose context says preference (semantic_kind) or tagged preference
//	facts        other memories about the user (kind user)
//	projects     decisions and memories tied to a repository (repo:<name>) or a project entity,
//	             grouped by that name; a dropped decision is left out
//	procedures   how the user works (kind procedural)
//
// Lessons, progress logs and general knowledge stay with recall. Within a section the user's own
// statements come first, then the most recently changed. The text block fits max_tokens: every
// section first gets up to profileFirstPass items, then the rest fill in section order, and omitted
// counts what did not fit. memory_ids names the memories behind the text. The sections repeat each
// entry with its provenance; a caller that set the budget to save context leaves them out.
//
// It reads memories the way GET /v1/memories does (ListMemories): the caller's read:memories grant
// per item, live rows only, reach for the given project_key (personal and general when none). With an
// agent in the scope it also reads the user's own scope without the agent, where the user's
// statements land (capture.go captureClaimScope), when the caller may. Restricted memories never
// appear; private ones only for a person who asks with include_private. revision changes whenever an
// included memory changes, so a client can cache the block by it.

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	profileDefaultTokens = 800
	profileMinTokens     = 50
	profileMaxTokens     = 8000
	// profileScanPages bounds the memories read per scope: pages of profilePage.
	profileScanPages = 5
	profilePage      = 100
	profileFirstPass = 3
	profileItemRunes = 400
	profileNoGroup   = "general"
)

// profileSections are the sections in the order they are filled and shown, with their headings.
var profileSections = []struct{ name, title string }{
	{"rules", "Standing rules"}, {"preferences", "Preferences"}, {"facts", "About the user"},
	{"projects", "Current projects"}, {"procedures", "How the user works"},
}

// ProfileInput asks for a profile of a scope.
type ProfileInput struct {
	Scope Scope
	// MaxTokens bounds the text block (50-8000, default 800).
	MaxTokens int
	// ProjectKey shows project-reach memories of that project; unset shows personal and general only.
	ProjectKey string
	// IncludePrivate adds private memories for a person; restricted ones never appear.
	IncludePrivate bool
	// OmitSections leaves out the entries with their provenance, which repeat the text.
	OmitSections bool
}

// Profile is the assembled summary. Text is the block for a system prompt; MemoryIDs are the memories
// of its lines, in the same order; Sections hold the same items with their provenance.
type Profile struct {
	Scope     Scope            `json:"scope"`
	Sections  []ProfileSection `json:"sections,omitzero"`
	Text      string           `json:"text"`
	MemoryIDs []string         `json:"memory_ids"`
	Tokens    int              `json:"tokens"`
	MaxTokens int              `json:"max_tokens"`
	// Omitted counts memories that belong in a section but did not fit max_tokens.
	Omitted int `json:"omitted"`
	// Scanned counts the active memories read; Truncated says the scan stopped at its bound.
	Scanned   int  `json:"scanned"`
	Truncated bool `json:"truncated"`
	// Revision is a hash of the included memories' ids and revisions: it changes when they change.
	Revision    string    `json:"revision"`
	GeneratedAt time.Time `json:"generated_at"`
	Authority   string    `json:"authority"`
}

// ProfileSection is one section of the profile.
type ProfileSection struct {
	Name    string        `json:"name"`
	Title   string        `json:"title"`
	Items   []ProfileItem `json:"items"`
	Omitted int           `json:"omitted"`
}

// ProfileItem is one memory in the profile, with what it came from.
type ProfileItem struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	// Group is the project a projects item belongs to.
	Group      string    `json:"group,omitempty"`
	Rule       string    `json:"rule,omitempty"`
	Entities   []string  `json:"entities,omitempty"`
	Reach      string    `json:"reach"`
	Scope      Scope     `json:"scope"`
	UserStated bool      `json:"user_stated"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// profileEntry is a memory picked for a section, before the budget.
type profileEntry struct {
	section string
	item    ProfileItem
}

// GetProfile assembles the profile of in.Scope.
func (s *Service) GetProfile(ctx context.Context, token string, in ProfileInput) (Profile, error) {
	if in.MaxTokens == 0 {
		in.MaxTokens = profileDefaultTokens
	}
	if err := checkFields(scopeRule(in.Scope), rangeRule("max_tokens", in.MaxTokens, profileMinTokens, profileMaxTokens)); err != nil {
		return Profile{}, err
	}
	if in.ProjectKey = projectKey(in.ProjectKey); !validProjectKey(in.ProjectKey) {
		return Profile{}, errProjectKey
	}
	actor, err := s.authorize(ctx, token, "read:memories", in.Scope, "", "")
	if err != nil {
		return Profile{}, err
	}
	out := Profile{Scope: in.Scope, MaxTokens: in.MaxTokens, GeneratedAt: time.Now().UTC(), Authority: AuthorityDataOnly}
	rows, err := s.profileRows(ctx, token, in, &out)
	if err != nil {
		return Profile{}, err
	}
	private := in.IncludePrivate && actor.Role == roleHuman
	entries := []profileEntry{}
	for _, r := range rows {
		if r.Sensitivity == "restricted" || r.Sensitivity == "private" && !private {
			continue
		}
		if section, group := profileSection(r); section != "" {
			entries = append(entries, profileEntry{section: section, item: profileItemOf(r, group)})
		}
	}
	fitProfile(&out, entries)
	if in.OmitSections {
		out.Sections = nil
	}
	return out, nil
}

// profileScopes are the scopes a profile reads: the asked one and, with an agent, the user's own.
func profileScopes(scope Scope) []Scope {
	if scope.AgentID == "" {
		return []Scope{scope}
	}
	user := scope
	user.AgentID = ""
	return []Scope{scope, user}
}

// profileRows reads the live memories of the profile's scopes through ListMemories, which checks
// the caller's grant per item. A second scope the caller may not read is left out.
func (s *Service) profileRows(ctx context.Context, token string, in ProfileInput, out *Profile) ([]Record, error) {
	rows := []Record{}
	for i, scope := range profileScopes(in.Scope) {
		list := MemoryListInput{Scope: scope, Status: statusActive, Limit: profilePage, ProjectKey: &in.ProjectKey}
		for page := 0; ; page++ {
			if page == profileScanPages {
				out.Truncated = true
				break
			}
			res, err := s.ListMemories(ctx, token, list)
			if i > 0 && errors.Is(err, ErrDenied) {
				break
			}
			if err != nil {
				return nil, err
			}
			rows = append(rows, res.Items...)
			if res.NextCursor == "" {
				break
			}
			list.Cursor = res.NextCursor
		}
	}
	out.Scanned = len(rows)
	return rows, nil
}

// profileSection is the section a memory belongs in ("" for none) and, for projects, its group.
func profileSection(r Record) (string, string) {
	switch {
	case ruleOf(r) != "":
		return "rules", ""
	case r.MemoryContext != nil && r.MemoryContext.SemanticKind == "preference" || slices.Contains(r.Tags, "preference"):
		return "preferences", ""
	case r.Kind == "user":
		return "facts", ""
	case r.Kind == "procedural":
		return "procedures", ""
	}
	group := profileProject(r)
	if slices.Contains(r.Tags, decisionStatusTagPrefix+"dropped") || r.Kind != "decision" && group == "" {
		return "", ""
	}
	return "projects", cmp.Or(group, profileNoGroup)
}

// profileProject names the project a memory is tied to: its repository tag, else a project entity.
func profileProject(r Record) string {
	for _, t := range r.Tags {
		if name, ok := strings.CutPrefix(t, "repo:"); ok && name != "" {
			return name
		}
	}
	for _, e := range r.Entities {
		if strings.EqualFold(e.Type, "project") && e.Name != "" {
			return e.Name
		}
	}
	return ""
}

func profileItemOf(r Record, group string) ProfileItem {
	text := strings.Join(strings.Fields(r.Text), " ")
	if utf8.RuneCountInString(text) > profileItemRunes {
		text = string([]rune(text)[:profileItemRunes-1]) + "…"
	}
	item := ProfileItem{ID: r.ID, Revision: r.Revision, Kind: r.Kind, Text: text, Group: group, Rule: ruleOf(r), Reach: memoryReach(r),
		Scope: r.Scope, UserStated: userStated(r) || statedByUser(r), UpdatedAt: r.UpdatedAt}
	for _, e := range r.Entities {
		if e.Name != "" && !slices.Contains(item.Entities, e.Name) {
			item.Entities = append(item.Entities, e.Name)
		}
	}
	return item
}

// profileOrder puts the user's own statements first, then the newest change, then the id.
func profileOrder(a, b profileEntry) int {
	if a.item.UserStated != b.item.UserStated {
		if a.item.UserStated {
			return -1
		}
		return 1
	}
	if c := b.item.UpdatedAt.Compare(a.item.UpdatedAt); c != 0 {
		return c
	}
	return strings.Compare(a.item.ID, b.item.ID)
}

// fitProfile picks the entries that fit the budget, fills the sections and renders the text.
func fitProfile(out *Profile, entries []profileEntry) {
	slices.SortStableFunc(entries, profileOrder)
	bySection := map[string][]profileEntry{}
	for _, e := range entries {
		bySection[e.section] = append(bySection[e.section], e)
	}
	b := profileBudget{left: out.MaxTokens, next: map[string]int{}, kept: map[string][]ProfileItem{}}
	for _, limit := range []int{profileFirstPass, len(entries)} {
		for _, sec := range profileSections {
			b.fill(sec.name, sec.title, bySection[sec.name], limit)
		}
	}
	out.Sections, out.MemoryIDs = []ProfileSection{}, []string{}
	hash := []string{}
	for _, sec := range profileSections {
		items := b.kept[sec.name]
		omitted := len(bySection[sec.name]) - len(items)
		out.Omitted += omitted
		if len(items) == 0 && omitted == 0 {
			continue
		}
		if items == nil {
			items = []ProfileItem{}
		}
		slices.SortStableFunc(items, func(a, c ProfileItem) int { return strings.Compare(a.Group, c.Group) })
		out.Sections = append(out.Sections, ProfileSection{Name: sec.name, Title: sec.title, Items: items, Omitted: omitted})
		for _, it := range items {
			out.MemoryIDs = append(out.MemoryIDs, it.ID)
			hash = append(hash, it.ID+"@"+strconv.FormatInt(it.Revision, 10))
		}
	}
	out.Text = renderProfile(out.Sections)
	out.Tokens = estimateTokens(out.Text)
	out.Revision = ContentHash(strings.Join(hash, "\n"))
}

// profileBudget tracks the tokens left, the next entry of each section and what each section kept.
type profileBudget struct {
	left int
	next map[string]int
	kept map[string][]ProfileItem
}

// fill takes the section's next entries that fit, up to limit in total. One that does not fit is
// passed for good: the budget only shrinks.
func (b *profileBudget) fill(name, title string, entries []profileEntry, limit int) {
	for len(b.kept[name]) < limit && b.next[name] < len(entries) {
		e := entries[b.next[name]]
		b.next[name]++
		cost := estimateTokens(profileLine(e.item))
		if len(b.kept[name]) == 0 {
			cost += estimateTokens("## " + title + "\n")
		}
		if cost > b.left {
			continue
		}
		b.left -= cost
		b.kept[name] = append(b.kept[name], e.item)
	}
}

func profileLine(it ProfileItem) string {
	if it.Group != "" {
		return "- [" + it.Group + "] " + it.Text + "\n"
	}
	return "- " + it.Text + "\n"
}

// renderProfile writes the sections as a compact markdown block.
func renderProfile(sections []ProfileSection) string {
	var b strings.Builder
	for _, sec := range sections {
		if len(sec.Items) == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## " + sec.Title + "\n")
		for _, it := range sec.Items {
			b.WriteString(profileLine(it))
		}
	}
	return b.String()
}

// parseProfileQuery reads GET /v1/profile's query.
func parseProfileQuery(raw string) (ProfileInput, error) {
	q, err := queryParams(raw, "workspace_id", "project_id", "user_id", "agent_id", "max_tokens", "project_key", "include_private", "include_sections")
	if err != nil {
		return ProfileInput{}, err
	}
	in := ProfileInput{Scope: Scope{WorkspaceID: q.Get("workspace_id"), ProjectID: q.Get("project_id"), UserID: q.Get("user_id"), AgentID: q.Get("agent_id")}, ProjectKey: q.Get("project_key")}
	if v := q.Get("max_tokens"); v != "" {
		if in.MaxTokens, err = strconv.Atoi(v); err != nil || in.MaxTokens == 0 {
			return ProfileInput{}, checkFields(rangeRule("max_tokens", 0, profileMinTokens, profileMaxTokens))
		}
	}
	includeSections := true
	for _, f := range []struct {
		name string
		to   *bool
	}{{"include_private", &in.IncludePrivate}, {"include_sections", &includeSections}} {
		switch v := q.Get(f.name); v {
		case "":
		case "true", "false":
			*f.to = v == "true"
		default:
			return ProfileInput{}, invalidf("%s: must be true or false", f.name)
		}
	}
	in.OmitSections = !includeSections
	return in, nil
}

func registerProfileHTTP(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/profile", func(w http.ResponseWriter, r *http.Request) {
		in, err := parseProfileQuery(r.URL.RawQuery)
		if err != nil {
			respond(w, nil, err)
			return
		}
		v, err := s.GetProfile(r.Context(), bearer(r), in)
		respond(w, v, err)
	})
}
