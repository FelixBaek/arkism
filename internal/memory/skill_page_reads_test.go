package memory

import (
	"context"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type queryCounter struct{ n atomic.Int64 }

func (c *queryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	return ctx
}
func (c *queryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// The home screen counts skills and the skill list sorts them by quality, both over every skill of the space.
// Reading each skill's records one by one took 5 seconds with 200 skills.
func TestSkillListReadsGroupsNotSkills(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	now := time.Now().UTC()
	const skills = 40
	for i := range skills {
		id := fmt.Sprintf("skill-%02d", i)
		source := Record{ID: "source-" + id, Scope: scopeA, Kind: "skill_file", Status: statusActive, Revision: 1, Text: id, CreatedAt: now, UpdatedAt: now}
		analysis := &SkillAnalysis{SkillID: id, Version: "1", ContentHash: ContentHash(id), Name: id, Description: id, Problem: id, UseWhen: []string{id}, InputFormat: id, OutputFormat: id, SuccessCriteria: []string{id}, Verification: []string{id}, SourcePath: "/skills/" + id + "/SKILL.md", SourceFile: "SKILL.md"}
		if i == 25 {
			analysis.AvoidWhen = []string{"never"} // the only complete analysis: first by quality
		}
		version := Record{ID: "version-" + id, Scope: scopeA, Kind: importedSkillBaselineKind, Status: statusActive, Revision: 1, SkillID: id, Analysis: analysis, Sources: refs(source), CreatedAt: now, UpdatedAt: now, CreatedByType: roleHuman, ApprovedBy: "human-1"}
		parent := Record{ID: id, Scope: scopeA, Kind: "skill", Status: statusActive, Revision: 1, ActiveVersion: version.ID, Sources: refs(source), CreatedAt: now, UpdatedAt: now}
		if i == 7 {
			source.PrivacyQuarantined = true // waiting for erasure: must stay out of the list
		}
		for collection, record := range map[string]Record{"sources": source, colSkillVersions: version, colSkills: parent} {
			if err := p.Insert(testCtx, collection, record); err != nil {
				t.Fatal(err)
			}
		}
	}
	page, err := f.svc.ListSkills(testCtx, f.human, scopeA, 100, "")
	if err != nil || len(page.Items) != skills-1 || !reflect.DeepEqual(page.Withheld, []string{"skill-07"}) {
		t.Fatal(err, len(page.Items), page.Withheld)
	}
	for i, item := range page.Items { // a page of one skill reads nothing ahead: both ways must agree
		after := ""
		if i > 0 {
			after = page.Items[i-1].ID
			if after == "skill-06" {
				continue // the withheld skill comes next
			}
		}
		one, err := f.svc.ListSkills(testCtx, f.human, scopeA, 1, after)
		if err != nil || len(one.Items) != 1 || !reflect.DeepEqual(one.Items[0], item) {
			t.Fatal(err, one.Items, item)
		}
	}

	counter := &queryCounter{}
	cfg := p.pool.Config()
	cfg.ConnConfig.Tracer = counter
	counted, err := pgxpool.NewWithConfig(testCtx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer counted.Close()
	old := p.pool
	p.pool = counted
	defer func() { p.pool = old }()
	best, err := f.svc.QuerySkillCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, Sort: "quality", Limit: 1})
	if err != nil || best.Total != skills-1 || best.Items[0].ID != "skill-25" {
		t.Fatal(err, best.Total, best.Items)
	}
	if n := counter.n.Load(); n > skills {
		t.Fatalf("%d queries for %d skills", n, skills)
	}
}
