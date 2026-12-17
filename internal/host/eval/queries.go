// Package eval is `arkism eval`: it measures retrieval quality (Recall@K, MRR) and cost (estimated
// injected tokens, latency) of a fixed query set under three conditions — no memory, a static
// guidance file, and Arkism memory and skills — and writes the numbers as a table and as JSON for CI.
// It measures retrieval only; it does not judge whether an agent then solved its task.
package eval

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Query kinds: a memory recall (POST /v1/search) or a skill routing (POST /v1/skills/route).
const (
	KindRecall     = "recall"
	KindSkillRoute = "skill_route"

	defaultK = 5
	maxK     = 50
)

// Query is one labeled question of the query file.
type Query struct {
	ID    string `json:"id,omitempty" yaml:"id,omitempty"`
	Query string `json:"query" yaml:"query"`
	Kind  string `json:"kind" yaml:"kind"`
	K     int    `json:"k,omitempty" yaml:"k,omitempty"`
	// ExpectedIDs are the memory ids a recall should return; ExpectedSkillIDs the skill (or skill
	// version) ids a routing should offer. A query uses the list of its kind.
	ExpectedIDs      []string `json:"expected_ids,omitempty" yaml:"expected_ids,omitempty"`
	ExpectedSkillIDs []string `json:"expected_skill_ids,omitempty" yaml:"expected_skill_ids,omitempty"`
}

// Expected is the id list that labels this query's kind.
func (q Query) Expected() []string {
	if q.Kind == KindSkillRoute {
		return q.ExpectedSkillIDs
	}
	return q.ExpectedIDs
}

type queryFile struct {
	Queries []Query `json:"queries" yaml:"queries"`
}

// LoadQueries reads a .json, .yaml or .yml query file: a list of queries, or {"queries": [...]}.
func LoadQueries(path string) ([]Query, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var queries []Query
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json":
		queries, err = parseJSON(raw)
	case ".yaml", ".yml":
		queries, err = parseYAML(raw)
	default:
		return nil, fmt.Errorf("%s: the query file must end in .json, .yaml or .yml", path)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return queries, validate(queries)
}

func parseJSON(raw []byte) ([]Query, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var list []Query
		return list, strictJSON(trimmed, &list)
	}
	var file queryFile
	return file.Queries, strictJSON(trimmed, &file)
}

func strictJSON(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func parseYAML(raw []byte) ([]Query, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if len(root.Content) == 1 && root.Content[0].Kind == yaml.SequenceNode {
		var list []Query
		return list, strictYAML(raw, &list)
	}
	var file queryFile
	return file.Queries, strictYAML(raw, &file)
}

func strictYAML(raw []byte, v any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	return dec.Decode(v)
}

// validate fills defaults (id, k) and refuses a query that cannot be scored.
func validate(queries []Query) error {
	if len(queries) == 0 {
		return errors.New("the query file has no queries")
	}
	seen := map[string]bool{}
	for i := range queries {
		q := &queries[i]
		if q.ID == "" {
			q.ID = fmt.Sprintf("q-%04d", i+1)
		}
		if q.K == 0 {
			q.K = defaultK
		}
		if err := checkQuery(*q, seen); err != nil {
			return fmt.Errorf("query %s: %w", q.ID, err)
		}
		seen[q.ID] = true
	}
	return nil
}

func checkQuery(q Query, seen map[string]bool) error {
	switch {
	case seen[q.ID]:
		return errors.New("duplicate id")
	case strings.TrimSpace(q.Query) == "":
		return errors.New("query is empty")
	case q.Kind != KindRecall && q.Kind != KindSkillRoute:
		return fmt.Errorf("kind must be %q or %q", KindRecall, KindSkillRoute)
	case q.K < 1 || q.K > maxK:
		return fmt.Errorf("k must be between 1 and %d", maxK)
	case len(q.Expected()) == 0:
		if q.Kind == KindSkillRoute {
			return errors.New("expected_skill_ids is empty")
		}
		return errors.New("expected_ids is empty")
	}
	return nil
}
