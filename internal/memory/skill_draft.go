package memory

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Callers must authorize external transfer and validate lesson provenance before
// calling a drafter. This interface has no evaluation dataset or answer field.
type SkillDraftLesson struct {
	TaskType           string `json:"task_type"`
	Lesson             string `json:"lesson"`
	VerificationMethod string `json:"verification_method"`
}
type SkillDraftInput struct {
	SkillID          string             `json:"skill_id"`
	Path             string             `json:"path"`
	BaselineContent  string             `json:"baseline_content"`
	BaselineAnalysis *SkillAnalysis     `json:"baseline_analysis"`
	Lessons          []SkillDraftLesson `json:"lessons"`
}
type SkillDraft struct {
	Content  string        `json:"content"`
	Analysis SkillAnalysis `json:"analysis"`
}
type SkillDrafter interface {
	Generator() Generator
	Draft(context.Context, SkillDraftInput) (SkillDraft, ProviderUsage, error)
}

type ChatSkillDrafter struct {
	Config    LLMConfig
	TextModel WikiLLM
}

// skillModelTimeout bounds one analysis or draft call. Both routes answer later when slow, so the
// limit is the model's, not the request's; a long draft takes over a minute on a slow provider.
const skillModelTimeout = 5 * time.Minute

func (a *ChatSkillDrafter) Generator() Generator {
	if a.TextModel != nil {
		g := a.TextModel.Generator()
		g.PromptVersion, g.PipelineVersion = "skill-draft-v5", "arkism-skill-draft-v1"
		return g
	}
	return Generator{Model: a.Config.Model, PromptVersion: "skill-draft-v5", PipelineVersion: "arkism-skill-draft-v1"}
}

func invalidSkillDraftInput(in SkillDraftInput) bool {
	if !validRunLabel(in.SkillID, 256) || !strings.HasSuffix(in.Path, "SKILL.md") || strings.TrimSpace(in.Path) != in.Path || strings.IndexFunc(in.Path, unicode.IsControl) >= 0 || len(in.Path) > 4096 || len(in.Lessons) < improvementMinRuns || len(in.Lessons) > 16 || !safeTransfer(structuredText(in)) {
		return true
	}
	if in.BaselineAnalysis == nil {
		if in.BaselineContent != "" {
			return true
		}
	} else if !validAnalysis(in.BaselineAnalysis) || in.BaselineAnalysis.SkillID != in.SkillID || in.BaselineContent == "" || in.BaselineAnalysis.ContentHash != ContentHash(in.BaselineContent) {
		return true
	}
	for _, lesson := range in.Lessons {
		if strings.TrimSpace(lesson.TaskType) == "" || strings.TrimSpace(lesson.Lesson) == "" || strings.TrimSpace(lesson.VerificationMethod) == "" {
			return true
		}
	}
	return false
}

func (a *ChatSkillDrafter) Draft(ctx context.Context, in SkillDraftInput) (SkillDraft, ProviderUsage, error) {
	var zero SkillDraft
	if invalidSkillDraftInput(in) {
		return zero, ProviderUsage{}, ErrInvalid
	}
	g := a.Generator()
	if !validGenerator(&g) {
		return zero, ProviderUsage{}, ErrUnavailable
	}
	// Exclude baseline evaluation statistics and catalog identity from model data.
	if in.BaselineAnalysis != nil {
		clone := *in.BaselineAnalysis
		clone.EvaluationStats = nil
		clone.SkillID, clone.Version, clone.ContentHash, clone.SourcePath, clone.SourceFile = "", "", "", "", ""
		in.BaselineAnalysis = &clone
	}
	reply, err := completeSkillChat(ctx, a.Config, a.TextModel, chatRequest{op: "skill draft", provider: "skill_llm", maxTokens: 8192, jsonOut: true, timeout: skillModelTimeout,
		system: skillDraftSystemPrompt(in), user: structuredText(in)})
	if err != nil {
		return zero, ProviderUsage{}, err
	}
	// From here on the model has answered: what is refused is its answer, and asking again is safe.
	usage := reply.usage
	if usage.TotalTokens == 0 || usage.InputTokens > usage.TotalTokens || usage.OutputTokens > usage.TotalTokens-usage.InputTokens {
		return zero, ProviderUsage{}, errModelAnswer
	}
	if !reply.complete {
		return zero, usage, errModelAnswer
	}
	raw := reply.text
	out, err := decodeSkillDraft(in, raw)
	return out, usage, err
}

func normalizeSkillDraft(in SkillDraftInput, out *SkillDraft) error {
	if strings.TrimSpace(out.Content) == "" || !safeTransfer(structuredText(out)) {
		return ErrDenied
	}
	analysis := &out.Analysis
	analysis.SkillID, analysis.ContentHash = in.SkillID, ContentHash(out.Content)
	analysis.Version, analysis.SourcePath, analysis.SourceFile = analysis.ContentHash[:16], in.Path, "SKILL.md"
	analysis.EvaluationStats = map[string]float64{"runs": 0, "passed": 0, "failed": 0}
	if !validAnalysis(analysis) || !safeTransfer(structuredText(out)) || !draftCapabilitiesWithin(in.BaselineAnalysis, analysis) {
		return ErrDenied
	}
	return nil
}

// This bounds declared capabilities, not arbitrary natural-language behavior.
// Independent evaluation and human approval remain mandatory.
func draftCapabilitiesWithin(base, candidate *SkillAnalysis) bool {
	if base == nil {
		base = &SkillAnalysis{}
	}
	if candidate.Reads && !base.Reads || candidate.Writes && !base.Writes || candidate.ExternalTransfer && !base.ExternalTransfer {
		return false
	}
	for _, pair := range [][2][]string{
		{base.Tools, candidate.Tools}, {base.APIs, candidate.APIs},
		{base.Permissions, candidate.Permissions}, {base.SecretNames, candidate.SecretNames},
		{base.Dependencies, candidate.Dependencies}, {base.IrreversibleActions, candidate.IrreversibleActions},
	} {
		for _, value := range pair[1] {
			if !slices.Contains(pair[0], value) {
				return false
			}
		}
	}
	return true
}

// All schema keys must be present. Null is accepted only for slices/maps (as
// emitted by the schema); null booleans must not silently become false.
func completeDraftJSON(raw string) bool {
	return completeDraftResponseJSON(raw, "content")
}

func completeDraftResponseJSON(raw, bodyKey string) bool {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if !uniqueJSONValue(decoder) {
		return false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return false
	}
	var root, schema map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &root) != nil || len(root) != 2 || root[bodyKey] == nil || root["analysis"] == nil || strings.TrimSpace(string(root[bodyKey])) == "null" {
		return false
	}
	if bodyKey == "edits" && !completeDraftEditsJSON(root[bodyKey]) {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(root["analysis"], &fields) != nil {
		return false
	}
	_ = json.Unmarshal([]byte(structuredText(SkillAnalysis{})), &schema)
	if len(fields) != len(schema) {
		return false
	}
	for key, expected := range schema {
		value, ok := fields[key]
		if !ok || string(value) == "null" && string(expected) != "null" {
			return false
		}
	}
	return true
}

func completeDraftEditsJSON(raw json.RawMessage) bool {
	var edits []map[string]json.RawMessage
	if json.Unmarshal(raw, &edits) != nil || len(edits) == 0 || len(edits) > maxSkillDraftEdits {
		return false
	}
	for _, edit := range edits {
		if len(edit) != 3 {
			return false
		}
		for _, key := range []string{"old_text", "new_text", "lesson_index"} {
			if edit[key] == nil || strings.TrimSpace(string(edit[key])) == "null" {
				return false
			}
		}
	}
	return true
}

func uniqueJSONValue(decoder *json.Decoder) bool {
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return true
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for decoder.More() {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
			if !uniqueJSONValue(decoder) {
				return false
			}
		}
	case '[':
		for decoder.More() {
			if !uniqueJSONValue(decoder) {
				return false
			}
		}
	default:
		return false
	}
	_, err = decoder.Token()
	return err == nil
}
