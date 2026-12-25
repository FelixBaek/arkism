package memory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/skillscan"
)

// Arkism's automatic check of one stored skill version: the rules of the host check (internal/skillscan) over
// the SKILL.md and the companion files the server keeps. It reads only and names places, never matched text.

const (
	skillReviewMaxBytes   = 64000 // arkism skill-review refuses the same size
	skillCheckKeepFinds   = 50
	skillProblemHeader    = "front_matter_missing"
	skillProblemSize      = "too_large"
	skillProblemSecret    = "secret_like_text"
	skillProblemModified  = "content_changed"
	skillVersionCheckKind = "skill_version_check"
)

// SkillVersionCheck is what the check of a version says.
type SkillVersionCheck struct {
	Authority string `json:"authority"`
	SkillID   string `json:"skill_id"`
	VersionID string `json:"version_id"`
	Revision  int64  `json:"revision"`
	Status    string `json:"status"`
	// Problems stop an approval: no name or description, too large, a text that looks like a secret, a changed body.
	Problems []string `json:"problems"`
	// Verdict (SAFE, CAUTION, DO_NOT_INSTALL) and Findings, worst first and at most 50 of FindingsTotal, are what
	// a person should know before agents use the version.
	Verdict       string              `json:"verdict"`
	RiskScore     int                 `json:"risk_score"`
	Findings      []skillscan.Finding `json:"findings"`
	FindingsTotal int                 `json:"findings_total"`
	// UnreadFiles are kept by their hash only, so nobody can say what is in them.
	UnreadFiles []SkillUnreadFile `json:"unread_files"`
	// SHA256 names exactly this result: an approval quotes it, so nobody approves what he has not seen.
	SHA256 string `json:"sha256"`
}

// SkillUnreadFile is a companion the server keeps no text of; Reason is binary, too_large, limit or secret.
type SkillUnreadFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// ConfirmSkillCheckInput is a person's answer to the check of one version.
type ConfirmSkillCheckInput struct {
	Scope            Scope  `json:"scope"`
	ExpectedRevision int64  `json:"expected_revision"` // of the version
	SHA256           string `json:"sha256"`            // of the check the person saw
	// AcceptFindings says the person read the findings of a check that is not SAFE and wants the version anyway.
	AcceptFindings bool `json:"accept_findings,omitempty"`
}

// CheckSkillVersion runs the automatic check over one stored version. Like the zip export it needs
// read:skill_versions and read:sources.
func (s *Service) CheckSkillVersion(ctx context.Context, token string, scope Scope, id string) (SkillVersionCheck, error) {
	_, check, err := storedSkillCheck(id, func(col, id string) (Record, error) { return s.Get(ctx, token, col, scope, id) })
	return check, err
}

// storedSkillCheck checks the version id with the files get returns for it.
func storedSkillCheck(id string, get func(col, id string) (Record, error)) (Record, SkillVersionCheck, error) {
	version, err := get(colSkillVersions, id)
	if err != nil {
		return Record{}, SkillVersionCheck{}, err
	}
	if unavailableSkillVersion(version, version.SkillID) {
		return Record{}, SkillVersionCheck{}, ErrNotFound
	}
	source, err := get("sources", version.Sources[0].SourceID)
	if err != nil {
		return Record{}, SkillVersionCheck{}, err
	}
	if staleSkillSource(source, version) || mismatchedSkillBundle(source, version) {
		return Record{}, SkillVersionCheck{}, ErrConflict
	}
	return version, checkSkillFiles(version, source), nil
}

// ConfirmSkillCheck records the check as the independent evaluation that approving a version, or going back to an
// earlier one, needs. The check runs again over the stored files: it must still say what the person saw, and one that
// is not SAFE needs accept_findings. People only. It approves nothing by itself: that stays the transition (or the
// rollback), which takes this evaluation as its validation_id.
func (s *Service) ConfirmSkillCheck(ctx context.Context, token, id string, in ConfirmSkillCheckInput) (Ref, error) {
	if in.ExpectedRevision < 1 || len(in.SHA256) != 64 {
		return Ref{}, ErrInvalid
	}
	d, err := s.authorize(ctx, token, "transition:skill_versions", in.Scope, id, "")
	if err != nil {
		return Ref{}, err
	}
	if d.Role != roleHuman {
		return Ref{}, ErrDenied
	}
	var out Ref
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		version, check, err := storedSkillCheck(id, func(col, id string) (Record, error) { return tx.Get(ctx, col, in.Scope, id) })
		if err != nil {
			return err
		}
		if err = refuseSkillCheck(version, check, in); err != nil {
			return err
		}
		if out, err = recordSkillCheck(ctx, tx, version, check); err != nil {
			return err
		}
		return audit(ctx, tx, in.Scope, d.PrincipalID, "check:skill_versions", id)
	})
	if err != nil {
		return Ref{}, err
	}
	return out, nil
}

// refuseSkillCheck says why the person's answer does not hold for what is stored now.
func refuseSkillCheck(version Record, check SkillVersionCheck, in ConfirmSkillCheckInput) error {
	switch {
	case version.Revision != in.ExpectedRevision:
		return revisionConflict(in.ExpectedRevision, version.Revision)
	case version.Status == statusActive:
		return reasonError{ErrConflict, "status: the version is already in use"}
	case version.ComparisonPlan != nil:
		return reasonError{ErrConflict, "comparison_plan: this version needs a passing comparison, not the automatic check"}
	case check.SHA256 != in.SHA256:
		return reasonError{ErrConflict, "sha256: the check now says something else; read it again"}
	case len(check.Problems) > 0:
		return reasonError{ErrConflict, "problems: " + strings.Join(check.Problems, ", ")}
	case check.Verdict != skillscan.Safe && !in.AcceptFindings:
		return reasonError{ErrConflict, "accept_findings: the check is " + check.Verdict + "; a person has to confirm its findings"}
	}
	return nil
}

// recordSkillCheck stores the check once per version, revision and result. The server is its author, so it never
// counts as the version's own writer judging himself.
func recordSkillCheck(ctx context.Context, tx Tx, version Record, check SkillVersionCheck) (Ref, error) {
	id := "skill-check-" + ContentHash(structuredText(version.Scope)+"/"+version.ID+"/"+strconv.FormatInt(version.Revision, 10)+"/"+check.SHA256)
	old, err := tx.Get(ctx, "evaluations", version.Scope, id)
	if err == nil {
		return Ref{Collection: "evaluations", ID: id, Revision: old.Revision}, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Ref{}, err
	}
	text := []string{fmt.Sprintf("Automatic check (rules %s): %s, %d findings", skillscan.Version, check.Verdict, check.FindingsTotal)}
	for _, f := range check.Findings {
		text = append(text, f.Label())
	}
	passed, now := true, time.Now().UTC()
	err = insertSourceRecord(ctx, tx, "evaluations", Record{ID: id, Scope: version.Scope, Kind: skillVersionCheckKind, Status: statusActive, Revision: 1,
		Text: strings.Join(text, "\n"), Sources: version.Sources, Target: &Ref{Collection: colSkillVersions, ID: version.ID, Revision: version.Revision},
		Passed: passed, Evaluation: &Evaluation{EvalType: "automated_check", Passed: &passed}, Sensitivity: version.Sensitivity,
		CreatedAt: now, UpdatedAt: now, CreatedBy: "memoryd", CreatedByType: roleService})
	return Ref{Collection: "evaluations", ID: id, Revision: 1}, err
}

// checkSkillFiles is the check itself; source is the version's SKILL.md with its companions.
func checkSkillFiles(version, source Record) SkillVersionCheck {
	out := SkillVersionCheck{Authority: AuthorityDataOnly, SkillID: version.SkillID, VersionID: version.ID, Revision: version.Revision,
		Status: version.Status, Problems: skillProblems(version, source.Text), UnreadFiles: []SkillUnreadFile{}}
	paths, files := []string{"SKILL.md"}, map[string]string{"SKILL.md": source.Text}
	if source.SkillBundle != nil {
		for _, f := range source.SkillBundle.Files {
			if f.Omitted != "" {
				out.UnreadFiles = append(out.UnreadFiles, SkillUnreadFile{Path: f.Path, Reason: f.Omitted})
			} else if _, twice := files[f.Path]; !twice {
				paths, files[f.Path] = append(paths, f.Path), f.Content
			}
		}
	}
	all := skillscan.Scan(paths, func(path string) []byte { return skillscan.Text([]byte(files[path])) })
	all = append(importedSkillFindings(version.SkillSecurityCheck, all), all...)
	all = append(all, withheldSecretFindings(out.UnreadFiles, all)...)
	slices.SortStableFunc(all, func(a, b skillscan.Finding) int {
		return skillscan.SeverityRank[a.Severity] - skillscan.SeverityRank[b.Severity]
	})
	out.RiskScore, out.Verdict = skillscan.Verdict(all)
	if c := version.SkillSecurityCheck; c != nil && c.Verdict == skillDoNotInstall {
		out.Verdict = skillDoNotInstall // the importer also read the files the server keeps no text of
	}
	out.Findings, out.FindingsTotal = append([]skillscan.Finding{}, all[:min(len(all), skillCheckKeepFinds)]...), len(all)
	out.SHA256 = ContentHash(structuredText(struct {
		Rules, Version, Content, Bundle, Verdict string
		Problems                                 []string
		Findings                                 []skillscan.Finding
		Unread                                   []SkillUnreadFile
	}{skillscan.Version, version.ID, ContentHash(source.Text), version.SkillBundleSHA256, out.Verdict, out.Problems, all, out.UnreadFiles}))
	return out
}

// skillProblems are the reasons a version cannot be approved at all. A version that was in use before may come back
// without a description or longer than a new one could be.
func skillProblems(version Record, text string) []string {
	problems, before := []string{}, version.Status == "superseded"
	if keys, _, ok := skillscan.FrontMatter(text); !before && (!ok || keys["name"] == "" || keys["description"] == "") {
		problems = append(problems, skillProblemHeader)
	}
	if !before && len(text) > skillReviewMaxBytes {
		problems = append(problems, skillProblemSize)
	}
	if containsSecret(text) {
		problems = append(problems, skillProblemSecret)
	}
	if version.Analysis == nil || version.Analysis.ContentHash != ContentHash(text) {
		problems = append(problems, skillProblemModified)
	}
	return problems
}

// withheldSecretFindings names each companion the server refused to keep because it looks like it holds a secret,
// unless known already has a secret in that file.
func withheldSecretFindings(unread []SkillUnreadFile, known []skillscan.Finding) []skillscan.Finding {
	var out []skillscan.Finding
	for _, f := range unread {
		if f.Reason == "secret" && !slices.ContainsFunc(known, func(k skillscan.Finding) bool { return k.Category == "secret" && k.File == f.Path }) {
			out = append(out, skillscan.Finding{Category: "secret", Pattern: "withheld_file", Severity: "HIGH", File: f.Path})
		}
	}
	return out
}

// importedSkillFindings are the importer's labels ("category · pattern · severity · file:line") this check has not
// made itself: they can lie in a file the server keeps only by its hash.
func importedSkillFindings(check *SkillSecurityCheck, own []skillscan.Finding) []skillscan.Finding {
	if check == nil {
		return nil
	}
	var out []skillscan.Finding
	for _, label := range check.TopFindings {
		if slices.ContainsFunc(own, func(f skillscan.Finding) bool { return f.Label() == label }) {
			continue
		}
		part := strings.Split(label, " · ")
		if len(part) != 4 {
			continue
		}
		if _, known := skillscan.SeverityRank[part[2]]; !known {
			continue
		}
		colon := max(strings.LastIndex(part[3], ":"), 0)
		line, _ := strconv.Atoi(part[3][min(colon+1, len(part[3])):]) // 0: the label was cut before its line
		out = append(out, skillscan.Finding{Category: part[0], Pattern: part[1], Severity: part[2], File: part[3][:colon], Line: line})
	}
	return out
}

func (s *Service) coreHTTPGetV1SkillVersionsIdCheck(w http.ResponseWriter, r *http.Request) {
	scope, err := parseSourceTraceQuery(r.URL.RawQuery)
	if err != nil {
		respond(w, nil, err)
		return
	}
	v, e := s.CheckSkillVersion(r.Context(), bearer(r), scope, r.PathValue("id"))
	respond(w, v, e)
}

func (s *Service) coreHTTPPostV1SkillVersionsIdCheck(w http.ResponseWriter, r *http.Request) {
	var in ConfirmSkillCheckInput
	if !decode(w, r, &in) {
		return
	}
	v, e := s.ConfirmSkillCheck(r.Context(), bearer(r), r.PathValue("id"), in)
	respond(w, v, e)
}
