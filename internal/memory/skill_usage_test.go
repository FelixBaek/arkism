package memory

import (
	"context"
	"fmt"
	"maps"
	"testing"
	"time"
)

// usageRepo answers as Postgres does, from the lists a test sets.
type usageRepo struct {
	*fakeRepo
	recent, history []SkillUse
	reads           int
}

func (r *usageRepo) SkillUsageSince(context.Context, Scope, time.Time) ([]SkillUse, error) {
	return r.recent, nil
}
func (r *usageRepo) SkillHistory(context.Context, Scope, time.Time) ([]SkillUse, error) {
	r.reads++
	return r.history, nil
}

func seedNamedSkill(t *testing.T, store Repository, scope Scope, id, name string) {
	t.Helper()
	now, key := time.Now().UTC().Truncate(time.Millisecond), ContentHash(id)
	source := Record{ID: "source-" + key, Scope: scope, Kind: "skill_file", Status: statusActive, Revision: 1, Text: id, CreatedAt: now, UpdatedAt: now}
	analysis := &SkillAnalysis{SkillID: id, Version: "1", ContentHash: ContentHash(id), Name: name, Description: id, Problem: id, UseWhen: []string{id}, InputFormat: id, OutputFormat: id, SuccessCriteria: []string{id}, Verification: []string{id}, SourcePath: "/skills/" + id + "/SKILL.md", SourceFile: "SKILL.md"}
	version := Record{ID: "version-" + key, Scope: scope, Kind: importedSkillBaselineKind, Status: statusActive, Revision: 1, SkillID: id, Analysis: analysis, Sources: refs(source), CreatedAt: now, UpdatedAt: now, CreatedByType: roleHuman, ApprovedBy: "human-1"}
	parent := Record{ID: id, Scope: scope, Kind: "skill", Status: statusActive, Revision: 1, ActiveVersion: version.ID, Sources: refs(source), CreatedAt: now, UpdatedAt: now}
	for collection, record := range map[string]Record{"sources": source, colSkillVersions: version, colSkills: parent} {
		if err := store.Insert(testCtx, collection, record); err != nil {
			t.Fatal(collection, err)
		}
	}
}

func skillUsesByID(t *testing.T, s *Service, token string) map[string]SkillUse {
	t.Helper()
	page, err := s.SkillUsage(testCtx, token, scopeA, 60)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]SkillUse{}
	for _, u := range page.Items {
		out[u.SkillID] = u
	}
	return out
}

// A skill that ran long ago is "unused"; one nothing was ever recorded for is not, and neither is one that
// only the agents' own logs show.
func TestSkillUsageTellsUnusedFromNeverRecorded(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC()
	repo := &usageRepo{fakeRepo: f.repo,
		recent: []SkillUse{{SkillID: "reported", Count: 5, Failures: 2, LastUsed: now.Add(-time.Hour), ByRuntime: map[string]int{"codex": 5}}},
		history: []SkillUse{
			{SkillID: "reported", LastUsed: now.Add(-time.Hour)},
			{SkillID: "reported", Count: 3, Logged: 3, LastUsed: now.Add(-time.Minute), ByRuntime: map[string]int{"claude_code": 3}},
			{SkillID: "logged", Count: 2, Logged: 2, LastUsed: now.Add(-48 * time.Hour), ByRuntime: map[string]int{"claude_code": 2}},
			{SkillID: "stale", LastUsed: now.Add(-90 * 24 * time.Hour)},
		}}
	f.svc.Repo = repo
	for _, id := range []string{"reported", "logged", "stale", "silent"} {
		seedNamedSkill(t, repo, scopeA, id, id)
	}

	uses := skillUsesByID(t, f.svc, f.human)
	r := uses["reported"]
	if r.Count != 8 || r.Logged != 3 || r.Failures != 2 || !r.LastUsed.Equal(now.Add(-time.Minute)) || !maps.Equal(r.ByRuntime, map[string]int{"codex": 5, "claude_code": 3}) {
		t.Fatalf("reported and logged uses add up: %+v", r)
	}
	if l := uses["logged"]; l.Count != 2 || l.Logged != 2 {
		t.Fatalf("a log is a use: %+v", l)
	}
	if s, ok := uses["stale"]; !ok || s.Count != 0 || s.LastUsed.IsZero() {
		t.Fatalf("an older use is listed with count 0: %+v", s)
	}
	if _, ok := uses["silent"]; ok {
		t.Fatal("a skill without any record has no row")
	}
	page, err := f.svc.QuerySkillCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, State: "unused"})
	if err != nil || page.Total != 1 || page.Items[0].ID != "stale" {
		t.Fatalf("only the skill that ran before is unused: %v %+v", err, page.Items)
	}

	// Reported runs show at once; the logs are read again after a few minutes, and for each caller apart.
	repo.recent = nil
	if uses = skillUsesByID(t, f.svc, f.human); uses["reported"].Count != 3 || repo.reads != 1 {
		t.Fatalf("held history: %+v, %d reads", uses["reported"], repo.reads)
	}
	if skillUsesByID(t, f.svc, f.human2); repo.reads != 2 {
		t.Fatalf("another caller reads with its own rights: %d reads", repo.reads)
	}
}

func TestLoggedSkillUsesFollowTheName(t *testing.T) {
	log := func(name string, n int) SkillUse {
		return SkillUse{SkillID: name, Count: n, Logged: n, ByRuntime: map[string]int{"claude_code": n}}
	}
	uses := mergeSkillUses(loggedSkillUses(map[string]string{
		"writing/korean-writing": "korean-writing", "claude/korean-writing": "korean-writing", // two copies of one skill
		"figma/skills/figma-use": "Figma Use", "tools/pdf-v2": "PDF", "noname": "", "idle": "idle",
	}, []SkillUse{log("korean-writing", 2), log("/Korean-Writing", 1), log("figma:figma-use", 4), log("pdf", 5), log("pdf-v2", 1), log("plugin:", 9), log("unknown", 7)}))
	got := map[string]int{}
	for _, u := range uses {
		got[u.SkillID] = u.Count
	}
	if !maps.Equal(got, map[string]int{"writing/korean-writing": 3, "claude/korean-writing": 3, "figma/skills/figma-use": 4, "tools/pdf-v2": 6}) {
		t.Fatal(got)
	}
}

func TestPostgresSkillUsageReadsSessionLogs(t *testing.T) {
	p := isolatedPostgres(t)
	if err := p.initTraceSchema(testCtx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	day := func(n int) time.Time { return now.AddDate(0, 0, -n) }
	session := func(scope Scope, id string, ended time.Time, skills map[string]int) {
		t.Helper()
		u := UsageSession{Agent: "claude_code", Device: "server", SessionID: id, StartedAt: ended, EndedAt: ended, Skills: skills}
		if err := p.Insert(testCtx, colUsageSessions, Record{ID: id, Scope: scope, Kind: colUsageSessions, Status: statusActive, Revision: 1, UsageSession: &u, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	other := scopeA
	other.UserID = "someone-else"
	agent := scopeA
	agent.AgentID = "claude_code"
	session(scopeA, "recent", day(1), map[string]int{"korean-writing": 3})
	session(agent, "recent-agent", day(2), map[string]int{"korean-writing": 1})
	session(scopeA, "before", day(90), map[string]int{"korean-writing": 5, "old-skill": 1})
	session(scopeA, "no-skill", day(1), nil)
	session(scopeA, "bad-clock", time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC), map[string]int{"korean-writing": 50})
	session(scopeA, "absurd-1", day(1), map[string]int{"absurd": 1 << 62})
	session(scopeA, "absurd-2", day(1), map[string]int{"absurd": 1 << 62})
	session(other, "theirs", day(1), map[string]int{"korean-writing": 100})
	for i, u := range []struct {
		skill string
		at    time.Time
	}{{"reported", day(1)}, {"reported", day(80)}, {"long-ago", day(200)}} {
		id := fmt.Sprintf("trace-%d", i)
		if _, err := p.q().Exec(testCtx, `INSERT INTO execution_traces(id,organization_id,project_id,user_id,agent_id,thread_id,agent_run_id,status,started_at,finished_at,payload_raw,sensitivity,inspection,request_hash,created_by,created_at)
VALUES($1,$2,$3,$4,'codex','t',$1,'completed',$5,$5,'','internal','{}','h','p',$5)`, id, scopeA.WorkspaceID, scopeA.ProjectID, scopeA.UserID, u.at); err != nil {
			t.Fatal(err)
		}
		if _, err := p.q().Exec(testCtx, `INSERT INTO source_events(id,trace_id,organization_id,project_id,user_id,agent_id,kind,occurred_at,payload,payload_raw,sensitivity,inspection,request_hash,created_at)
VALUES($1,$1,$2,$3,$4,'codex',$5,$6,jsonb_build_object('skill_id',$7::text,'runtime','codex','status','success'),'','internal','{}','h',$6)`, id, scopeA.WorkspaceID, scopeA.ProjectID, scopeA.UserID, skillUsageEventKind, u.at, u.skill); err != nil {
			t.Fatal(err)
		}
	}
	for id, name := range map[string]string{"writing/korean-writing": "korean-writing", "old-skill": "old-skill", "absurd": "absurd", "reported": "reported", "long-ago": "long-ago", "silent": "silent"} {
		seedNamedSkill(t, p, scopeA, id, name)
	}
	f := newFixture(t)
	f.svc.Repo = p
	uses := skillUsesByID(t, f.svc, f.human)
	k := uses["writing/korean-writing"]
	if k.Count != 4 || k.Logged != 4 || !k.LastUsed.Equal(day(1)) || !maps.Equal(k.ByRuntime, map[string]int{"claude_code": 4}) {
		t.Fatalf("logged uses of the window, every agent, this person only: %+v", k)
	}
	if o := uses["old-skill"]; o.Count != 0 || !o.LastUsed.Equal(day(90)) {
		t.Fatalf("only an older log: %+v", o)
	}
	if a := uses["absurd"]; a.Count != 2000000 {
		t.Fatalf("absurd counts are capped: %+v", a)
	}
	if r := uses["reported"]; r.Count != 1 || r.Logged != 0 || !r.LastUsed.Equal(day(1)) || !maps.Equal(r.ByRuntime, map[string]int{"codex": 1}) {
		t.Fatalf("reported: %+v", r)
	}
	if l := uses["long-ago"]; l.Count != 0 || !l.LastUsed.Equal(day(200)) {
		t.Fatalf("reported long ago: %+v", l)
	}
	if _, ok := uses["silent"]; ok || len(uses) != 5 {
		t.Fatalf("no record, no row: %+v", uses)
	}
}
