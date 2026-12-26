package memory

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tiktoken-go/tokenizer"
)

// errContextUnmeasurable: this text is too long or too unbroken to count within the work limits.
var errContextUnmeasurable = errors.New("context text cannot be measured")

// packContext counts the exact data string, including provenance and authority.
// Greedy whole-item packing over the bounded memory and side lanes; no optimal knapsack.
func packContext(ctx context.Context, out *ContextBundle, budget int, encoding string, conversation ...bool) error {
	codec, err := tokenizer.Get(tokenizer.Encoding(encoding))
	if err != nil {
		return ErrInvalid
	}
	data := struct {
		Conversation      []packedHit `json:"conversation,omitempty"`
		Authority         string      `json:"authority"`
		Items             []packedHit `json:"items"`
		Provisional       []packedHit `json:"provisional,omitempty"`
		ProvisionalNotice string      `json:"provisional_notice,omitempty"`
	}{Authority: AuthorityDataOnly, Items: []packedHit{}}
	workBytes := 0
	measure := func() (string, int, error) {
		if ctx.Err() != nil {
			return "", 0, ErrUnavailable
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return "", 0, ErrUnavailable
		}
		// The upstream BPE merge is quadratic on long unbroken pieces.
		// shortcut: bound lexical runs and total work; use a faster tokenizer
		// if legitimate documents exceed these explicit service limits.
		workBytes += len(raw)
		if len(raw) > 1<<20 || workBytes > 8<<20 || !boundedTokenRuns(string(raw)) {
			return "", 0, errContextUnmeasurable
		}
		n, err := codec.Count(string(raw))
		if err != nil {
			return "", 0, ErrUnavailable
		}
		return string(raw), n, nil
	}
	text, count, err := measure()
	if err != nil {
		return err
	}
	if count > budget {
		return ErrInvalid
	}
	p := contextPacker{measure: measure, budget: budget, text: text, count: count}
	items, err := p.add(out, out.Items, &data.Items, "token_budget")
	if err != nil {
		return err
	}
	// Provisional candidates come after approved items, only within what is left.
	if len(out.Provisional) > 0 {
		data.ProvisionalNotice = out.ProvisionalNotice
	}
	provisional, err := p.add(out, out.Provisional, &data.Provisional, "provisional_token_budget")
	if err != nil {
		return err
	}
	if len(data.Provisional) == 0 {
		data.ProvisionalNotice = ""
	}
	if len(conversation) > 0 && conversation[0] {
		turns, err := p.add(out, out.Conversation, &data.Conversation, "conversation_token_budget")
		if err != nil {
			return err
		}
		out.Conversation = turns
	}
	out.Items, out.Provisional, out.ProvisionalNotice = append([]Hit{}, items...), provisional, data.ProvisionalNotice
	out.ContextData, out.TokensUsed, out.TokenEncoding = p.text, p.count, encoding
	return nil
}

// contextPacker holds the last measured context that fit the budget.
type contextPacker struct {
	measure func() (string, int, error)
	budget  int
	text    string
	count   int
}

// add appends hits to lane one at a time, keeping each only while the whole context fits, and
// returns the ones it kept. A hit that cannot be measured (one long unbroken text) is left out; it
// never fails the others.
func (p *contextPacker) add(out *ContextBundle, hits []Hit, lane *[]packedHit, reason string) ([]Hit, error) {
	var kept []Hit
	for _, h := range hits {
		*lane = append(*lane, packHit(h))
		candidate, n, err := p.measure()
		if errors.Is(err, errContextUnmeasurable) {
			*lane = (*lane)[:len(*lane)-1]
			noteContextDrop(out, "unmeasurable_text")
			continue
		}
		if err != nil {
			return nil, err
		}
		if n > p.budget {
			*lane = (*lane)[:len(*lane)-1]
			noteContextDrop(out, reason)
			if reason == "token_budget" {
				out.BudgetDropped++
			}
			continue
		}
		p.text, p.count, kept = candidate, n, append(kept, h)
	}
	return kept, nil
}

// packedHit is a hit as a model reads it: its words, when it is from, how far to trust it, and the
// ref to open the rest with. The other fields of Hit are only in the response's items.
type packedHit struct {
	Collection string `json:"collection"`
	ID         string `json:"id"`
	Revision   int64  `json:"revision"`
	Kind       string `json:"kind,omitempty"`
	Text       string `json:"text"`
	Summary    string `json:"summary,omitempty"`
	// Happened is the day, or the first and last day, the content says it happened; Saved the day it
	// was recorded; EffectiveAt the day it holds from when that is another one.
	Happened    string `json:"happened,omitempty"`
	Saved       string `json:"saved,omitempty"`
	EffectiveAt string `json:"effective_at,omitempty"`
	// The conditions the memory was approved with.
	ValidFrom     string `json:"valid_from,omitempty"`
	Applicability string `json:"applicability,omitempty"`
	Uncertainty   string `json:"uncertainty,omitempty"`

	ConflictPending   bool               `json:"conflict_pending,omitempty"`
	PendingCorrection *PendingCorrection `json:"pending_correction,omitempty"`
	ValidToProposal   *ValidToProposal   `json:"valid_to_proposal,omitempty"`
	Supersedes        []Ref              `json:"supersedes,omitempty"`
	Derived           bool               `json:"derived,omitempty"`
	Tags              []string           `json:"tags,omitempty"`
	SourceURL         string             `json:"source_url,omitempty"`
	// Parts the search asked for with include.
	SourceTraces []SourceTrace   `json:"source_traces,omitempty"`
	Entities     []HitEntity     `json:"entities,omitempty"`
	Attachments  []HitAttachment `json:"attachments,omitempty"`
	SourceFacts  []IncludedFact  `json:"source_facts,omitempty"`
	TrustLevel   string          `json:"trust_level,omitempty"`
	Authority    string          `json:"authority"`
}

func packHit(h Hit) packedHit {
	out := packedHit{
		Collection: h.Collection, ID: h.ID, Revision: h.Revision, Kind: h.Kind, Text: h.Text, Summary: h.Summary,
		ConflictPending: h.ConflictPending, PendingCorrection: h.PendingCorrection, ValidToProposal: h.ValidToProposal, Supersedes: h.Supersedes,
		Derived: h.Derived, SourceURL: h.SourceURL, SourceTraces: h.SourceTraces, Entities: h.Entities, Attachments: h.Attachments, SourceFacts: h.SourceFacts,
		TrustLevel: h.TrustLevel, Authority: h.Authority,
	}
	if o := h.Occurred; o != nil && !o.From.IsZero() {
		first, last := occurredDays(o)
		out.Happened = first
		if last > first {
			out.Happened += "/" + last
		}
	}
	zone := serverZone()
	day := func(t time.Time) string { return t.In(zone).Format(time.DateOnly) }
	if at := cmp.Or(h.CollectedAt, h.CreatedAt); at != nil {
		out.Saved = day(*at)
	}
	if at := h.EffectiveAt; at != nil && day(*at) != out.Saved {
		out.EffectiveAt = day(*at)
	}
	if c := h.MemoryContext; c != nil {
		out.ValidFrom, out.Applicability, out.Uncertainty = c.ValidFrom, c.Applicability, c.Uncertainty
	}
	for _, tag := range h.Tags {
		if IsRecallLabel(tag) {
			out.Tags = append(out.Tags, tag)
		}
	}
	return out
}

// Both whitespace and non-whitespace runs can form a single BPE piece.
func boundedTokenRuns(text string) bool {
	run := 0
	space := false
	for _, r := range text {
		next := unicode.IsSpace(r)
		if next != space {
			run = 0
			space = next
		}
		run += utf8.RuneLen(r)
		if run > 4096 {
			return false
		}
	}
	return true
}

// tokenPacker keeps adding items (counted as their JSON) while the cl100k token count
// stays under the cap; used starts at the caller's fixed overhead.
type tokenPacker struct {
	codec tokenizer.Codec
	cap   int
	used  int
}

func newTokenPacker(capacity, overhead int) (*tokenPacker, error) {
	codec, err := tokenizer.Get(tokenizer.Cl100kBase)
	if err != nil {
		return nil, ErrUnavailable
	}
	return &tokenPacker{codec: codec, cap: capacity, used: overhead}, nil
}

func (p *tokenPacker) fits(v any) bool {
	n := p.count(v)
	if p.used+n > p.cap {
		return false
	}
	p.used += n
	return true
}

func (p *tokenPacker) count(v any) int {
	raw, _ := json.Marshal(v)
	n, err := p.codec.Count(string(raw))
	if err != nil {
		n = len(raw) / 3
	}
	return n
}
