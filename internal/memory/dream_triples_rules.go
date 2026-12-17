package memory

import (
	"context"
	"slices"
	"strings"
)

// Rules: within one sentence, two entity names with a known phrase between them (English) or a
// known particle and verb after the second (Korean). Names must be at most tripleGapMax bytes
// apart, so a long sentence does not pair unrelated names. The confidence is the phrase's.

const (
	tripleGapMax   = 48
	tripleAfterMax = 24
)

// tripleRule matches the text between two names (between) or right after the second (after);
// reverse makes the second name the relation's source.
type tripleRule struct {
	between, after []string
	relation       string
	reverse        bool
	confidence     float64
}

var tripleRules = []tripleRule{
	{between: []string{" was replaced by ", " is replaced by ", " replaced by "}, relation: "replaced_by", confidence: 0.9},
	{between: []string{" replaced ", " replaces "}, relation: "replaced_by", reverse: true, confidence: 0.85},
	{between: []string{" uses ", " use ", " is built on ", " runs on "}, relation: "uses", confidence: 0.85},
	{between: []string{" depends on ", " requires ", " relies on "}, relation: "depends_on", confidence: 0.85},
	{between: []string{" is part of ", " belongs to "}, relation: "part_of", confidence: 0.8},
	{between: []string{" is owned by ", " is maintained by "}, relation: "owned_by", confidence: 0.8},
	{between: []string{" was caused by ", " is caused by ", " because of ", " due to "}, relation: "caused_by", confidence: 0.8},
	{between: []string{" caused ", " causes ", " led to "}, relation: "caused_by", reverse: true, confidence: 0.75},
	{between: []string{"는 ", "은 ", "이 ", "가 ", "에서 "}, after: []string{"를 사용", "을 사용", "를 쓴", "을 쓴", "를 써", "을 써"}, relation: "uses", confidence: 0.85},
	{between: []string{"는 ", "은 ", "이 ", "가 "}, after: []string{"에 의존"}, relation: "depends_on", confidence: 0.85},
	{between: []string{"는 ", "은 ", "이 ", "가 "}, after: []string{"의 일부"}, relation: "part_of", confidence: 0.8},
	{between: []string{"를 ", "을 "}, after: []string{"로 교체", "으로 교체", "로 대체", "으로 대체", "로 바꿨", "으로 바꿨", "로 바꾸", "으로 바꾸"}, relation: "replaced_by", confidence: 0.85},
	{between: []string{" 때문에 ", "때문에 "}, relation: "caused_by", reverse: true, confidence: 0.75},
}

// nameSpan is where one entity's name (or alias) occurs in a lower-cased sentence.
type nameSpan struct {
	entity     *NamedEntity
	start, end int
}

// ruleTriples reads the note's triples by the rules. A name pairs with its neighbour, and past it
// only across a list ("A uses B and C"): a name between two others otherwise belongs to the phrase
// around it ("A replaced B with C" is not about A and C).
func ruleTriples(n tripleNote) []dreamTriple {
	out := []dreamTriple{}
	for _, sentence := range tripleSentences(strings.ToLower(n.memory.Text)) {
		spans := nameSpans(sentence, n.entities)
		for i, a := range spans {
			for j := i + 1; j < len(spans) && (j == i+1 || listJoiner(sentence[spans[j-1].end:spans[j].start])); j++ {
				if t, ok := matchTripleRule(sentence, a, spans[j]); ok {
					t.memory = n.memory
					out = append(out, t)
				}
			}
		}
	}
	return out
}

// listJoiner: the text between two names only lists them.
func listJoiner(gap string) bool {
	return slices.Contains([]string{",", "and", ", and", "or", ", or", "&", "와", "과", "및"}, strings.TrimSpace(gap))
}

// replacedWith reads "<who> replaced A with B": A replaced_by B; ok is false when the pair a, b is
// not that construction. A replace phrase followed by " with " is never "B replaced A".
func replacedWith(sentence string, a, b nameSpan) (dreamTriple, bool, bool) {
	verbs := []string{" replaced ", " replaces ", " swapped ", " swaps "}
	if strings.TrimSpace(sentence[a.end:b.start]) == "with" && slices.ContainsFunc(verbs, func(v string) bool { return strings.HasSuffix(sentence[:a.start], v) }) {
		return dreamTriple{source: a.entity.ID, target: b.entity.ID, relation: "replaced_by", origin: originRule, confidence: 0.85}, true, true
	}
	after := sentence[b.end:]
	return dreamTriple{}, false, strings.HasPrefix(after, " with ") && slices.ContainsFunc(verbs, func(v string) bool { return strings.Contains(sentence[a.end:b.start], v) })
}

func tripleSentences(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(".!?\n。;", r) })
}

// nameSpans finds each entity's first occurrence in the sentence, in text order; overlapping
// finds keep the earlier, longer name.
func nameSpans(sentence string, entities []*NamedEntity) []nameSpan {
	spans := []nameSpan{}
	for _, e := range entities {
		for _, name := range append([]string{e.Name}, e.Aliases...) {
			name = strings.ToLower(normalizeEntityName(name))
			if at := strings.Index(sentence, name); name != "" && at >= 0 {
				spans = append(spans, nameSpan{entity: e, start: at, end: at + len(name)})
				break
			}
		}
	}
	slices.SortFunc(spans, func(a, b nameSpan) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return b.end - a.end
	})
	out := []nameSpan{}
	for _, sp := range spans {
		if len(out) == 0 || sp.start >= out[len(out)-1].end {
			out = append(out, sp)
		}
	}
	return out
}

// matchTripleRule applies the first rule that matches the pair a (first) and b.
func matchTripleRule(sentence string, a, b nameSpan) (dreamTriple, bool) {
	if a.entity.ID == b.entity.ID || b.start < a.end || b.start-a.end > tripleGapMax {
		return dreamTriple{}, false
	}
	if t, ok, skip := replacedWith(sentence, a, b); ok || skip {
		return t, ok
	}
	between, after := sentence[a.end:b.start], sentence[b.end:min(len(sentence), b.end+tripleAfterMax)]
	for _, rule := range tripleRules {
		if !rule.matches(between, after) {
			continue
		}
		src, dst := a.entity.ID, b.entity.ID
		if rule.reverse {
			src, dst = dst, src
		}
		return dreamTriple{source: src, target: dst, relation: rule.relation, origin: originRule, confidence: rule.confidence}, true
	}
	return dreamTriple{}, false
}

func (rule tripleRule) matches(between, after string) bool {
	if len(rule.after) == 0 {
		return slices.ContainsFunc(rule.between, func(p string) bool { return strings.Contains(between, p) })
	}
	return slices.Contains(rule.between, between) && slices.ContainsFunc(rule.after, func(p string) bool { return strings.HasPrefix(after, p) })
}

const tripleSystem = `You read short notes and the named entities each one mentions. Each line is JSON: {"i":n,"text":"...","entities":["..."]}.
List the relations a note states outright between two of its own listed entities. Use only these relations: uses, depends_on, replaced_by, caused_by, part_of, owned_by, works_on, located_in. "A replaced_by B" means B took A's place; "A caused_by B" means B caused A. Do not guess beyond what the note says.
Answer with only JSON: {"triples":[{"i":0,"source":"...","relation":"...","target":"...","confidence":0.0-1.0}]}. Answer {"triples":[]} when there is none.`

type tripleAnswer struct {
	Triples []struct {
		I          int     `json:"i"`
		Source     string  `json:"source"`
		Relation   string  `json:"relation"`
		Target     string  `json:"target"`
		Confidence float64 `json:"confidence"`
	} `json:"triples"`
}

// modelTriples asks the dream model, once for the batch, when one is configured; a failed or
// refused call leaves the rules' and causal links' triples.
func (d *dreamer) modelTriples(ctx context.Context, notes []tripleNote) []dreamTriple {
	if !d.modelReady() {
		return nil
	}
	type line struct {
		I        int      `json:"i"`
		Text     string   `json:"text"`
		Entities []string `json:"entities"`
	}
	var b strings.Builder
	for i, n := range notes {
		l := line{I: i, Text: n.memory.Text}
		for _, e := range n.entities {
			l.Entities = append(l.Entities, e.Name)
		}
		b.WriteString(structuredText(l) + "\n")
	}
	var answer tripleAnswer
	ok, stop := d.ask(ctx, "triples", tripleSystem, b.String(), &answer)
	if !ok && !stop {
		d.skip("stage/triples", int64(d.run.ModelCalls), "model_answer_unusable", 0)
	}
	if !ok {
		return nil
	}
	out := []dreamTriple{}
	for _, t := range answer.Triples {
		if t.I < 0 || t.I >= len(notes) || !slices.Contains(tripleRelations, t.Relation) || t.Confidence <= 0 || t.Confidence > 1 {
			continue
		}
		src, dst := notes[t.I].entityNamed(t.Source), notes[t.I].entityNamed(t.Target)
		if src != nil && dst != nil && src.ID != dst.ID {
			out = append(out, dreamTriple{memory: notes[t.I].memory, source: src.ID, target: dst.ID, relation: t.Relation, origin: originModel, confidence: t.Confidence})
		}
	}
	return out
}
