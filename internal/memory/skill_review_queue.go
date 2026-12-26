package memory

import (
	"cmp"
	"context"
	"net/http"
	"sort"
	"time"
)

// The review queue a person watches in the app: the canaries running now (GET /v1/skill-canaries)
// and the candidate skill versions waiting for review (GET /v1/skill-drafts), dream drafts included.
// Both read at most skillQueueScanMax active or candidate rows of the space and say when they stopped
// there. Nothing here decides: evaluating and applying a canary and approving a version keep their
// own routes.
const skillQueueScanMax = 1000

// SkillCanaryItem is one live canary: its trial, the candidate it serves and the share of sessions.
type SkillCanaryItem struct {
	SkillID       string    `json:"skill_id"`
	TrialID       string    `json:"trial_id"`
	Runtime       string    `json:"runtime"`
	TrafficWeight int       `json:"traffic_weight"`
	Candidate     Ref       `json:"candidate"`
	StartedAt     time.Time `json:"started_at"`
	EndsAt        time.Time `json:"ends_at"`
}

type SkillCanaryList struct {
	Authority string            `json:"authority"`
	Items     []SkillCanaryItem `json:"items"`
	// Truncated: the scan stopped at skillQueueScanMax rows, so a canary may be missing.
	Truncated bool `json:"truncated,omitempty"`
}

// SkillDraftItem is one candidate skill version waiting for a person.
type SkillDraftItem struct {
	ID            string    `json:"id"`
	SkillID       string    `json:"skill_id"`
	Revision      int64     `json:"revision"`
	CreatedAt     time.Time `json:"created_at"`
	CreatedBy     string    `json:"created_by"`
	CreatedByType string    `json:"created_by_type,omitempty"`
	Name          string    `json:"name"`
	SourcePath    string    `json:"source_path,omitempty"`
	// Stale: the skill has moved to another version since (or is in the trash), so this one can no longer be applied.
	Stale bool `json:"stale,omitempty"`
}

type SkillDraftList struct {
	Authority string           `json:"authority"`
	Items     []SkillDraftItem `json:"items"`
	Truncated bool             `json:"truncated,omitempty"`
}

// humanQueueRead authorizes a person's read of one collection of the space.
func (s *Service) humanQueueRead(ctx context.Context, token, col string, scope Scope) error {
	if !validScope(scope) {
		return ErrInvalid
	}
	d, err := s.authorize(ctx, token, "read:"+col, scope, "", "")
	if err != nil {
		return err
	}
	if d.Role != roleHuman {
		return ErrDenied
	}
	return nil
}

// ListSkillCanaries lists the space's live canaries, newest first.
func (s *Service) ListSkillCanaries(ctx context.Context, token string, scope Scope) (SkillCanaryList, error) {
	out := SkillCanaryList{Authority: AuthorityDataOnly, Items: []SkillCanaryItem{}}
	if err := s.humanQueueRead(ctx, token, colSkillTrials, scope); err != nil {
		return out, err
	}
	rows, err := s.Repo.ListRecordsByStatus(ctx, scope, colSkillTrials, "active", skillQueueScanMax)
	if err != nil {
		return out, err
	}
	out.Truncated = len(rows) >= skillQueueScanMax
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		for _, pointer := range rows {
			if pointer.Kind != skillCanaryKind {
				continue
			}
			trial, live, err := liveSkillCanary(ctx, tx, pointer)
			if err != nil {
				return err
			}
			if live {
				t := trial.SkillTrial
				out.Items = append(out.Items, SkillCanaryItem{SkillID: trial.SkillID, TrialID: trial.ID, Runtime: t.Runtime, TrafficWeight: t.TrafficWeight,
					Candidate: t.Candidate, StartedAt: trial.CreatedAt, EndsAt: t.EndsAt})
			}
		}
		return nil
	})
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].StartedAt.After(out.Items[j].StartedAt) })
	return out, err
}

// ListSkillDrafts lists the space's candidate skill versions, newest first.
func (s *Service) ListSkillDrafts(ctx context.Context, token string, scope Scope) (SkillDraftList, error) {
	out := SkillDraftList{Authority: AuthorityDataOnly, Items: []SkillDraftItem{}}
	if err := s.humanQueueRead(ctx, token, colSkillVersions, scope); err != nil {
		return out, err
	}
	rows, err := s.Repo.ListRecordsByStatus(ctx, scope, colSkillVersions, "candidate", skillQueueScanMax)
	if err != nil {
		return out, err
	}
	out.Truncated = len(rows) >= skillQueueScanMax
	skills, err := s.skillsOf(ctx, scope, rows)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		skill := skills[r.SkillID]
		item := SkillDraftItem{ID: r.ID, SkillID: r.SkillID, Revision: r.Revision, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, CreatedByType: r.CreatedByType,
			Name: r.SkillID, Stale: !live(skill) || skill.ActiveVersion != r.BaseVersion}
		if r.Analysis != nil {
			item.Name, item.SourcePath = cmp.Or(r.Analysis.Name, r.SkillID), r.Analysis.SourcePath
		}
		out.Items = append(out.Items, item)
	}
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].CreatedAt.After(out.Items[j].CreatedAt) })
	return out, nil
}

// skillsOf reads the skills these versions belong to, by id. The app asks for the queue every few seconds, so it reads
// the skills of the space in pages, never one after the other.
func (s *Service) skillsOf(ctx context.Context, scope Scope, versions []Record) (map[string]Record, error) {
	skills := map[string]Record{}
	if len(versions) == 0 {
		return skills, nil
	}
	err := eachCatalogRecord(ctx, s.Repo, scope, colSkills, func(r Record) error { skills[r.ID] = r; return nil })
	return skills, err
}

func skillReviewQueueRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/skill-canaries", func(w http.ResponseWriter, r *http.Request) {
		v, e := s.ListSkillCanaries(r.Context(), bearer(r), scopeQuery(r))
		respond(w, v, e)
	})
	mux.HandleFunc("GET /v1/skill-drafts", func(w http.ResponseWriter, r *http.Request) {
		v, e := s.ListSkillDrafts(r.Context(), bearer(r), scopeQuery(r))
		respond(w, v, e)
	})
}
