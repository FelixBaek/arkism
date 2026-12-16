package memory

// Episodes into meaning: episodic memories of the last week that sit close together in meaning (cosine
// similarity of their stored vectors, the vectors the pgvector lane searches) are grouped before the
// consolidate stage, and each group goes to the model as one batch. A group the model finds states one
// thing is merged into one memory that supersedes its members (superseded_by points at the merged one),
// as any paraphrase merge does. Without stored vectors there are no groups, and without a model the
// stage does not run: both cases are deterministic no-ops.

import (
	"slices"
	"time"
)

const (
	dreamEpisodeWindow     = 7 * 24 * time.Hour // how far back an episode is grouped
	dreamEpisodeSimilarity = 0.85               // cosine similarity that puts two episodes in one group
	dreamEpisodeScanMax    = 300                // recent episodes compared pairwise per run
)

// episodeClusters groups the pool's recent episodic memories whose stored vectors (same space) reach
// dreamEpisodeSimilarity, single-link, within one kind and authority (batchKey). Groups of two or more,
// at most dreamBatchMax members each, in the pool's order.
func episodeClusters(pool []Record, now time.Time) [][]Record {
	eps := []Record{}
	for _, r := range pool {
		if r.Kind == "episodic" && now.Sub(r.CreatedAt) <= dreamEpisodeWindow && r.Embedding != nil && len(r.Embedding.Vector) > 0 && len(eps) < dreamEpisodeScanMax {
			eps = append(eps, r)
		}
	}
	parent := make([]int, len(eps))
	for i := range parent {
		parent[i] = i
	}
	root := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	for i := range eps {
		for j := i + 1; j < len(eps); j++ {
			if episodesClose(eps[i], eps[j]) {
				parent[root(j)] = root(i)
			}
		}
	}
	return episodeGroups(eps, root)
}

// episodesClose: same kind and authority, same vector space and a cosine of at least dreamEpisodeSimilarity.
func episodesClose(a, b Record) bool {
	return batchKey(a) == batchKey(b) && a.Embedding.Space == b.Embedding.Space && len(a.Embedding.Vector) == len(b.Embedding.Vector) &&
		cosine(a.Embedding.Vector, b.Embedding.Vector) >= dreamEpisodeSimilarity
}

// episodeGroups collects each root's members in order and keeps groups of two or more.
func episodeGroups(eps []Record, root func(int) int) [][]Record {
	byRoot, order := map[int][]Record{}, []int{}
	for i, r := range eps {
		k := root(i)
		if _, ok := byRoot[k]; !ok {
			order = append(order, k)
		}
		if len(byRoot[k]) < dreamBatchMax {
			byRoot[k] = append(byRoot[k], r)
		}
	}
	out := [][]Record{}
	for _, k := range order {
		if len(byRoot[k]) > 1 {
			out = append(out, byRoot[k])
		}
	}
	return out
}

// episodeBatches turns the episode groups into model batches, leaving out groups whose every member was
// already compared at its revision, as far as the run's model calls reach.
func (d *dreamer) episodeBatches(pool []Record) [][]Record {
	batches := [][]Record{}
	for _, group := range episodeClusters(pool, time.Now()) {
		if len(batches) >= d.set.modelCalls-d.run.ModelCalls {
			break
		}
		if !slices.ContainsFunc(group, func(r Record) bool { return !d.skipped("compared/"+r.ID, r.Revision) }) {
			continue
		}
		batches = append(batches, group)
	}
	return batches
}

// EpisodeIDs lists the ids of each episode group, for reports.
func episodeIDs(groups [][]Record) [][]string {
	out := [][]string{}
	for _, g := range groups {
		ids := []string{}
		for _, r := range g {
			ids = append(ids, r.ID)
		}
		out = append(out, ids)
	}
	return out
}
