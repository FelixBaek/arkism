package memory

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A skill tool is the module tools/<name>.wasm of an approved version's stored bundle. Bundles
// keep text only, so the module is stored as its base64 text companion tools/<name>.wasm.b64,
// best as one data URI line (data:application/wasm;base64,...): the secret check treats that
// as an encoded file, while a short bare base64 run can look like a key and is withheld.
// When the importer also pinned the binary tools/<name>.wasm by hash, the decoded bytes must
// match that hash.
var skillToolName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

const skillToolDataURI = "data:application/wasm;base64,"

// The statuses that went through approval. A candidate or a draft never runs.
var executableSkillStatuses = []string{"active", "approved", "superseded"}

type SkillToolInput struct {
	Scope     Scope           `json:"scope"`
	VersionID string          `json:"version_id"`
	TrialID   string          `json:"trial_id,omitempty"`
	Runtime   string          `json:"runtime,omitempty"`
	Input     json.RawMessage `json:"input"`
}

// SkillToolResult is a guest run: status success with output, or failure with a fixed code.
type SkillToolResult struct {
	Authority    string          `json:"authority"`
	SkillID      string          `json:"skill_id"`
	Version      int             `json:"resolved_version"`
	VersionID    string          `json:"version_id"`
	TrialID      string          `json:"trial_id,omitempty"`
	ToolName     string          `json:"tool_name"`
	ModuleSHA256 string          `json:"module_sha256"`
	Status       string          `json:"status"`
	ErrorCode    string          `json:"error_code,omitempty"`
	ExitCode     *uint32         `json:"exit_code,omitempty"`
	Output       json.RawMessage `json:"output,omitempty"`
	DurationMS   int64           `json:"duration_ms"`
}

// skillToolSlots bounds concurrent guest runs; each may hold up to 64 MiB.
var skillToolSlots = make(chan struct{}, 4)

// skillToolInputError names the first field of an execute request that is wrong (nil when none is).
func skillToolInputError(id, name string, in SkillToolInput) error {
	switch {
	case !validScope(in.Scope) || !validRunLabel(id, 256):
		return invalidf("scope and skill id: required")
	case !skillToolName.MatchString(name):
		return invalidf("name: a tool name matches %s", skillToolName)
	case !validRunLabel(in.VersionID, 256):
		return invalidf("version_id: required, the version load_skill returned")
	case in.TrialID != "" && !(validRunLabel(in.TrialID, 128) && trialRuntime(in.Runtime)) || in.TrialID == "" && in.Runtime != "":
		return invalidf("trial_id and runtime: a trial needs both, a stable run neither")
	case len(in.Input) > skillToolInputMax:
		return invalidf("input: %d bytes, over the limit of %d bytes (64 KiB)", len(in.Input), skillToolInputMax)
	case len(in.Input) == 0 || !json.Valid(in.Input):
		return invalidf("input: one JSON value is required")
	}
	return nil
}

// ExecuteSkillTool runs a tool of the exact version the caller loaded. The version is resolved
// with the same authorization, source and bundle checks as load_skill; only an approved
// version (or the active candidate of the named trial) runs.
func (s *Service) ExecuteSkillTool(ctx context.Context, token, id, name string, in SkillToolInput) (SkillToolResult, error) {
	if err := skillToolInputError(id, name, in); err != nil {
		return SkillToolResult{}, err
	}
	item, err := s.resolveSkillToolVersion(ctx, token, id, in)
	if err != nil {
		return SkillToolResult{}, err
	}
	module, err := skillToolModule(item, name)
	if err != nil {
		return SkillToolResult{}, err
	}
	out := SkillToolResult{Authority: AuthorityDataOnly, SkillID: item.SkillID, Version: item.Version, VersionID: item.VersionID,
		TrialID: in.TrialID, ToolName: name, ModuleSHA256: ContentHash(string(module))}
	select {
	case skillToolSlots <- struct{}{}:
		defer func() { <-skillToolSlots }()
	case <-ctx.Done():
		return SkillToolResult{}, ErrUnavailable
	}
	started := time.Now()
	output, err := runSkillTool(ctx, module, skillToolFiles(item.Bundle), in.Input, defaultSkillToolLimits())
	out.DurationMS = time.Since(started).Milliseconds()
	return skillToolOutcome(out, output, err)
}

func skillToolOutcome(out SkillToolResult, output json.RawMessage, err error) (SkillToolResult, error) {
	var failed *skillToolError
	switch {
	case err == nil:
		out.Status, out.Output = "success", output
	case errors.As(err, &failed):
		out.Status, out.ErrorCode = "failure", failed.Code
		if failed.Code == "exit_nonzero" {
			code := failed.ExitCode
			out.ExitCode = &code
		}
	default:
		return SkillToolResult{}, err
	}
	return out, nil
}

// resolveSkillToolVersion resolves id@N for the requested version (or the trial's latest
// approved ref) and refuses anything that is not that approved version.
func (s *Service) resolveSkillToolVersion(ctx context.Context, token, id string, in SkillToolInput) (ResolvedSkill, error) {
	ref := id + "@latest-approved"
	if in.TrialID == "" {
		number, err := s.skillVersionNumber(ctx, token, in.Scope, id, in.VersionID)
		if err != nil {
			return ResolvedSkill{}, err
		}
		ref = id + "@" + strconv.Itoa(number)
	}
	got, err := s.ResolveSkills(ctx, token, SkillResolveInput{Scope: in.Scope, Refs: []string{ref}, TrialID: in.TrialID, Runtime: in.Runtime})
	if err != nil {
		return ResolvedSkill{}, err
	}
	item := got.Items[0]
	if item.Error != "" || item.VersionID != in.VersionID || item.SkillID != id {
		return ResolvedSkill{}, ErrConflict
	}
	if in.TrialID != "" && item.TrialStatus != "active" {
		return ResolvedSkill{}, ErrConflict
	}
	if !slices.Contains(executableSkillStatuses, item.ValidationStatus) {
		return ResolvedSkill{}, ErrDenied
	}
	return item, nil
}

// skillVersionNumber is the position of versionID in the skill's history. ResolveSkills
// authorizes the same skill again before anything is served.
func (s *Service) skillVersionNumber(ctx context.Context, token string, scope Scope, id, versionID string) (int, error) {
	if _, err := s.authorize(ctx, token, "read:skills", scope, id, ""); err != nil {
		return 0, err
	}
	parent, err := s.Repo.Get(ctx, colSkills, scope, id)
	if err != nil {
		return 0, err
	}
	index := slices.Index(skillHistory(parent), versionID)
	if index < 0 {
		return 0, ErrNotFound
	}
	return index + 1, nil
}

// skillToolModule decodes tools/<name>.wasm.b64 from the resolved bundle.
func skillToolModule(item ResolvedSkill, name string) ([]byte, error) {
	if item.Bundle == nil {
		return nil, ErrNotFound
	}
	byPath := map[string]SkillBundleFile{}
	for _, f := range item.Bundle.Files {
		byPath[f.Path] = f
	}
	has := func(p string) bool { _, ok := byPath[p]; return ok }
	encoded := byPath[PinnedCompanionPath("tools/"+name+".wasm.b64", item.SkillID, item.sourcePath(), has)]
	if encoded.Path == "" || encoded.Omitted != "" {
		return nil, skillToolModuleMissing(name, encoded)
	}
	text := strings.TrimPrefix(strings.TrimSpace(encoded.Content), skillToolDataURI)
	module, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
	if err != nil || len(module) < 8 || string(module[:4]) != "\x00asm" {
		return nil, invalidf("tools/%s.wasm.b64: not a WebAssembly module; %s", name, skillToolModuleFormat)
	}
	binary := byPath[PinnedCompanionPath("tools/"+name+".wasm", item.SkillID, item.sourcePath(), has)]
	if binary.Path != "" && binary.SHA256 != ContentHash(string(module)) {
		return nil, ErrConflict
	}
	return module, nil
}

// skillToolModuleFormat is how a module must be stored, for the errors that find it missing or unreadable.
const skillToolModuleFormat = "store the module as tools/<name>.wasm.b64 holding one line data:application/wasm;base64,<module> (a bare base64 file is withheld by the secret check)"

// skillToolModuleMissing is the 404 for a bundle without a runnable module, saying where it must be.
func skillToolModuleMissing(name string, encoded SkillBundleFile) error {
	if encoded.Path != "" {
		return reasonError{ErrNotFound, fmt.Sprintf("tool %s: %s was withheld (%s); %s", name, encoded.Path, encoded.Omitted, skillToolModuleFormat)}
	}
	return reasonError{ErrNotFound, fmt.Sprintf("tool %s: the bundle has no tools/%s.wasm.b64; %s", name, name, skillToolModuleFormat)}
}

// skillToolFiles is the read-only view the guest sees under /bundle: the stored text files.
func skillToolFiles(bundle *SkillBundle) map[string]string {
	files := map[string]string{}
	if bundle == nil {
		return files
	}
	for _, f := range bundle.Files {
		if f.Omitted == "" {
			files[f.Path] = f.Content
		}
	}
	return files
}

func skillToolRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/skills/{id}/tools/{name}/execute", func(w http.ResponseWriter, r *http.Request) {
		var in SkillToolInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.ExecuteSkillTool(r.Context(), bearer(r), r.PathValue("id"), r.PathValue("name"), in)
		respond(w, out, e)
	})
}
