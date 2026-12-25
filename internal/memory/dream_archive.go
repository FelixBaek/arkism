package memory

// Archiving (active forgetting): an old memory nobody uses fades out of recall without being deleted.
// The dream scores each active memory by how much it is used, how long it has gone unused and how sure
// it was, decayed by its kind's half-life (recency.go); one old enough that scores under the threshold
// moves to archived. Recall and the default search read only active memories, so an archived one stops
// coming back; a search that asks for history (include_inactive with status archived) still finds it.
// A person brings one back with POST /v1/memories/{id}/restore or undoes the run (dream_undo.go).
//
// No model is needed and nothing a person relies on is touched: a pinned memory, a rule, what the
// user stated, a memory used recently, one in an open conflict, one a person undid before, one a person
// set a review date for that is still to come, and kinds without a half-life (user, procedural) are
// never archived.
//
// Settings: MEMORY_DREAM_ARCHIVE_SCORE (0.05; 0 turns archiving off), MEMORY_DREAM_ARCHIVE_AGE (1440h:
// untouched this long first), MEMORY_DREAM_ARCHIVE_RECENT (720h: a use this recent keeps it) and
// MEMORY_DREAM_ARCHIVE_MAX (50 per run). Invalid values keep the default.

import (
	"context"
	"errors"
	"math"
	"os"
	"slices"
	"strconv"
	"time"
)

const (
	memoryArchived     = "archived"
	archiveScanMax     = 5000 // active memories one run scores
	archiveDefaultConf = 0.5  // importance of a memory that carries no confidence
)

// archiveClock is the archive stage's clock (tests move it forward).
var archiveClock = time.Now

type archiveSettings struct {
	score       float64
	age, recent time.Duration
	max         int
}

// ArchiveCandidate is a memory the archive stage would move to archived, with why. Ids and numbers only.
type ArchiveCandidate struct {
	ID       string  `json:"id"`
	Kind     string  `json:"kind"`
	Score    float64 `json:"score"`
	IdleDays int     `json:"idle_days"`
	Uses     int     `json:"uses"`
	revision int64
}

func archiveConfig() archiveSettings {
	set := archiveSettings{score: 0.05, age: 60 * 24 * time.Hour, recent: 30 * 24 * time.Hour, max: 50}
	if f, err := strconv.ParseFloat(os.Getenv("MEMORY_DREAM_ARCHIVE_SCORE"), 64); err == nil && f >= 0 && f <= 1 {
		set.score = f
	}
	envDuration := func(name string, low, high time.Duration, into *time.Duration) {
		if d, err := time.ParseDuration(os.Getenv(name)); err == nil && d >= low && d <= high {
			*into = d
		}
	}
	envDuration("MEMORY_DREAM_ARCHIVE_AGE", 7*24*time.Hour, 10*365*24*time.Hour, &set.age)
	envDuration("MEMORY_DREAM_ARCHIVE_RECENT", 24*time.Hour, 365*24*time.Hour, &set.recent)
	if n, err := strconv.Atoi(os.Getenv("MEMORY_DREAM_ARCHIVE_MAX")); err == nil && n >= 0 && n <= 500 {
		set.max = n
	}
	return set
}

// archiveScore is importance × 2^(−idle/half-life) × (1 + ln(1+uses)), idle counted from the later of
// creation and the last use. ok is false for a kind that never decays.
func archiveScore(r Record, use MemoryUseCount, now time.Time) (score float64, idle time.Duration, ok bool) {
	half, ok := recencyHalfLife[r.Kind]
	if !ok {
		return 0, 0, false
	}
	ref := r.CreatedAt
	if use.Last.After(ref) {
		ref = use.Last
	}
	idle = max(0, now.Sub(ref))
	importance := archiveDefaultConf
	if r.Confidence != nil {
		importance = min(1, max(0, *r.Confidence))
	}
	return importance * math.Exp2(-float64(idle)/float64(half)) * (1 + math.Log1p(float64(use.Uses))), idle, true
}

// archiveExempt: a memory the archive stage never touches, whatever its score.
func archiveExempt(r Record, pinned map[string]bool, now time.Time) bool {
	return r.Status != statusActive || r.ConflictID != "" || r.ContentErased || r.PrivacyQuarantined || pinned[r.ID] ||
		userStated(r) || statedByUser(r) || ruleOf(r) != "" || slices.Contains(r.Tags, dreamUndoneTag) ||
		r.ReviewDueAt != nil && r.ReviewDueAt.After(now) ||
		r.ExpiresAt != nil && !r.ExpiresAt.After(now) // the expire stage retires those
}

// archiveCandidates scores the scope's old active memories and returns those under the threshold,
// lowest score first, at most set.max.
func (s *Service) archiveCandidates(ctx context.Context, scope Scope, set archiveSettings, now time.Time) ([]ArchiveCandidate, error) {
	out := []ArchiveCandidate{}
	if set.score <= 0 || set.max == 0 {
		return out, nil
	}
	rows, err := s.oldActiveMemories(ctx, scope, now.Add(-set.age))
	if err != nil || len(rows) == 0 {
		return out, err
	}
	pinned, err := s.pinnedMemoryIDs(ctx, scope)
	if err != nil {
		return nil, err
	}
	uses, err := s.useCountsByID(ctx, scope, rows)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		use := uses[r.ID]
		if archiveExempt(r, pinned, now) || !use.Last.IsZero() && now.Sub(use.Last) < set.recent {
			continue
		}
		if score, idle, ok := archiveScore(r, use, now); ok && score < set.score {
			out = append(out, ArchiveCandidate{ID: r.ID, Kind: r.Kind, Score: math.Round(score*1e4) / 1e4, IdleDays: int(idle.Hours() / 24), Uses: use.Uses, revision: r.Revision})
		}
	}
	slices.SortStableFunc(out, func(a, b ArchiveCandidate) int { return cmpFloat(a.Score, b.Score) })
	return out[:min(len(out), set.max)], nil
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// oldActiveMemories pages through the scope's active memories (id order, at most archiveScanMax) and
// keeps those neither created nor changed after cutoff.
func (s *Service) oldActiveMemories(ctx context.Context, scope Scope, cutoff time.Time) ([]Record, error) {
	out := []Record{}
	in := MemoryListInput{Scope: scope, Status: statusActive, Limit: 100}
	for scanned := 0; scanned < archiveScanMax; scanned += in.Limit {
		batch, err := s.Repo.ListMemories(ctx, in)
		if err != nil {
			return nil, err
		}
		page := batch[:min(len(batch), in.Limit)]
		for _, r := range page {
			if r.CreatedAt.Before(cutoff) && r.UpdatedAt.Before(cutoff) {
				out = append(out, r)
			}
		}
		if len(batch) <= in.Limit {
			break
		}
		in.Cursor = memoryListCursor(in, page[len(page)-1].ID)
	}
	return out, nil
}

// pinnedMemoryIDs are the memories a work agent or team of the scope (or of its project) pins.
func (s *Service) pinnedMemoryIDs(ctx context.Context, scope Scope) (map[string]bool, error) {
	out := map[string]bool{}
	for _, sc := range []Scope{scope, projectScope(scope)} {
		rows, err := s.Repo.ListRecords(ctx, sc, colCrew, 1000)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.Crew == nil {
				continue
			}
			for _, p := range r.Crew.Pinned {
				if p.Collection == colMemories {
					out[p.ID] = true
				}
			}
		}
	}
	return out, nil
}

// useCountsByID reads how often recall handed out each memory and when last.
func (s *Service) useCountsByID(ctx context.Context, scope Scope, rows []Record) (map[string]MemoryUseCount, error) {
	out := map[string]MemoryUseCount{}
	for start := 0; start < len(rows); start += memoryGraphMapNodes {
		ids := []string{}
		for _, r := range rows[start:min(len(rows), start+memoryGraphMapNodes)] {
			ids = append(ids, r.ID)
		}
		counts, err := s.Repo.MemoryUseCounts(ctx, scope, ids)
		if err != nil {
			return nil, err
		}
		for _, c := range counts {
			out[c.MemoryID] = c
		}
	}
	return out, nil
}

// archive moves old unused memories to archived. Without usage counts it archives nothing.
func (d *dreamer) archive(ctx context.Context) error {
	now := archiveClock().UTC()
	plan, err := d.s.archiveCandidates(ctx, d.scope, archiveConfig(), now)
	if errors.Is(err, ErrUnavailable) || errors.Is(err, ErrInvalid) {
		d.skip("stage/archive", 0, "usage_unavailable", 0)
		return nil
	} else if err != nil {
		return err
	}
	for _, c := range plan {
		if d.stop() {
			return nil
		}
		if err = d.archiveOne(ctx, c, now); err != nil {
			return err
		}
	}
	return nil
}

// archiveOne moves one memory to archived and logs it; a memory changed meanwhile is skipped.
func (d *dreamer) archiveOne(ctx context.Context, a ArchiveCandidate, now time.Time) error {
	c := DreamChange{Op: "archive", Target: colMemories + "/" + a.ID, Confidence: 1, After: memoryArchived,
		Reason: "unused " + strconv.Itoa(a.IdleDays) + "d, " + strconv.Itoa(a.Uses) + " uses, score " + strconv.FormatFloat(a.Score, 'f', 4, 64)}
	err := d.s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colMemories, d.scope, a.ID)
		if err != nil {
			return err
		}
		if cur.Revision != a.revision || cur.Status != statusActive || cur.ConflictID != "" {
			return ErrConflict
		}
		cur.Status, cur.Revision, cur.UpdatedAt = memoryArchived, a.revision+1, now
		if err = tx.Replace(ctx, colMemories, cur, a.revision); err != nil {
			return err
		}
		if err = audit(ctx, tx, d.scope, d.principal, "dream:archive:memories", a.ID); err != nil {
			return err
		}
		return d.logInTx(ctx, tx, &c, []dreamRow{{Collection: colMemories, ID: a.ID, BeforeStatus: statusActive, BeforeRevision: a.revision}})
	})
	if changed(err) {
		d.skip(colMemories+"/"+a.ID, a.revision, "changed", 1)
		return nil
	} else if err != nil {
		return err
	}
	d.logged(c)
	return nil
}
