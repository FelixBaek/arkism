package skills

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// load_skill rules:
//   - the body is never cut: a skill over the load budget is refused (a half workflow is
//     riskier than none);
//   - a session is pinned to the approved version it started with (the SessionStart hook pins
//     the listed skills; the first load pins any other). A mid-session approval does not swap
//     the skill: a bare id keeps serving the pinned version, and a request for another approved version,
//     or a hub answer that no longer matches the pin, is refused naming both versions.
// Pins live with the capture session state (host.SessionStore), not only in this process.

var routerSessions = host.DefaultSessionStore

// routerSessionKey is the agent session this MCP server serves: the id its hooks linked (or
// ARKISM_SESSION_ID), else this process's own thread. A remote session always uses its own thread:
// the linked id names the process that serves them all.
func routerSessionKey() string {
	if !remoteSession {
		if sid := routerSessions().AgentSession(); sid != "" {
			return sid
		}
	}
	return "mcp:" + sessionThread
}

// skillFits refuses a dangerous skill no person turned on for this runtime, a skill this runtime is
// marked unable to run (route_skills already leaves both out) and a skill body over the load budget
// instead of truncating it.
func skillFits(item map[string]any) error {
	if host.SkillHeld(item, routerRuntime) {
		return errSkillHeld
	}
	if routerRuntime != "" && orMap(item["compatibility"])[routerRuntime] == "unsupported" {
		return fmt.Errorf("skill_unsupported_runtime: %s@%s is marked unsupported on %s; not loaded",
			pyStr(item["skill_id"]), pyStr(item["resolved_version"]), routerRuntime)
	}
	if n := host.Len(str(item["instructions"])); n > host.SkillMaxChars {
		return fmt.Errorf("skill_too_large: %s@%s is %d chars, over the %d-char load budget; to read the whole skill, set ARKISM_SKILL_MAX_CHARS to at least %d in the router environment and reconnect",
			pyStr(item["skill_id"]), pyStr(item["resolved_version"]), n, host.SkillMaxChars, n)
	}
	return nil
}

// splitRef is "id" or "id@latest-approved" (number 0) or "id@N"; ok false for other forms.
func splitRef(ref string) (string, int, bool) {
	id, v, has := strings.Cut(ref, "@")
	if !has || v == "latest-approved" {
		return id, 0, id != ""
	}
	n, err := strconv.Atoi(v)
	return id, n, err == nil && n > 0 && id != ""
}

func pinRef(p host.SkillPin) string {
	if p.Version > 0 {
		return p.SkillID + "@" + strconv.Itoa(p.Version)
	}
	return p.SkillID + " (version_id " + p.VersionID + ")"
}

func servedPin(item map[string]any) host.SkillPin {
	n, _ := pyInt(item["resolved_version"])
	return host.SkillPin{SkillID: str(item["skill_id"]), VersionID: str(item["version_id"]), Version: int(n)}
}

func pinMatches(pin, served host.SkillPin) bool {
	return (pin.Version == 0 || pin.Version == served.Version) && (pin.VersionID == "" || pin.VersionID == served.VersionID)
}

// Raw IDs identify immutable records even when an older catalog numbered its history differently.
func requestedVersionMatches(number int, versionID string, served host.SkillPin) bool {
	if versionID != "" {
		return served.VersionID == versionID
	}
	return number == 0 || served.Version == number
}

func changedErr(pin, served host.SkillPin) error {
	return fmt.Errorf("skill_changed_in_session: this session is pinned to %s but the hub now serves %s@%d (version_id %s); not loaded. A new session picks up the new version",
		pinRef(pin), served.SkillID, served.Version, served.VersionID)
}

var errSkillNotFound = errors.New("skill_not_found")

// Approved workflow indexes can link another catalog skill by its SKILL.md path.
// Try the original catalog ID first, including when it literally ends in SKILL.md.
// Both lookups go through the usual resolver and session pins; no local file is read.
func loadCatalogSkill(ref, trialID string) (host.Obj, error) {
	out, err := loadSkill(ref, trialID)
	if err != errSkillNotFound || trialID != "" {
		return out, err
	}
	id, _, valid := splitRef(ref)
	directory, ok := strings.CutSuffix(id, "/SKILL.md")
	if !valid || !ok || directory == "." || !fs.ValidPath(directory) || strings.ContainsAny(directory, "\\:") {
		return out, err
	}
	return loadSkill(directory+strings.TrimPrefix(ref, id), "")
}

// Candidate reviews use an exact ref registered for file reads in this MCP
// connection. Only non-candidate loads participate in the approved session pin.
func loadSkill(skillID, trialID string) (host.Obj, error) {
	if trialID != "" {
		if versionIDRx.MatchString(skillID) || strings.Contains(skillID, "@") && !strings.HasSuffix(skillID, "@latest-approved") || !containsStr(routerRuntimes, routerRuntime) {
			return nil, errors.New("trial requires latest-approved and a configured runtime")
		}
		return loadSkillResolvedHub(skillID, trialID, nil)
	}
	expectedID := ""
	if versionIDRx.MatchString(skillID) {
		expectedID = skillID
		ref, err := numberedVersionRef(expectedID)
		if err != nil {
			return nil, err
		}
		skillID = ref
	}
	id, number, ok := splitRef(skillID)
	if !ok {
		return loadSkillResolvedHub(skillID, "", nil)
	}
	selection := skillSelection{id: id, number: number, versionID: expectedID, store: routerSessions(), sid: routerSessionKey()}
	selection.pin, _ = selection.store.SkillPin(selection.sid, id)
	return selection.load(skillID)
}

// One request's explicit selection and the immutable session pin it observed.
type skillSelection struct {
	id, versionID, sid string
	number             int
	store              host.SessionStore
	pin                host.SkillPin
}

var (
	errLegacyCandidate = errors.New("legacy candidate session pin")
	errResolvePinnedID = errors.New("resolve original session version")
)

func (s skillSelection) load(target string) (host.Obj, error) {
	if s.number == 0 && s.pin.Version > 0 {
		target = pinRef(s.pin)
	}
	out, err := loadSkillResolvedHub(target, "", s.accept)
	if errors.Is(err, errResolvePinnedID) {
		target, err = numberedVersionRef(s.pin.VersionID)
		if err == nil {
			s.versionID = s.pin.VersionID
			out, err = loadSkillResolvedHub(target, "", s.accept)
		}
	}
	if errors.Is(err, errLegacyCandidate) {
		return loadSkillResolvedHub(s.id+"@latest-approved", "", s.repair)
	}
	if err != nil && s.pin.SkillID != "" && s.number == 0 {
		return nil, fmt.Errorf("skill_pinned_version_unavailable: this session is pinned to %s: %w", pinRef(s.pin), err)
	}
	return out, err
}

func (s skillSelection) accept(item map[string]any) error {
	served := servedPin(item)
	if served.SkillID != s.id || !requestedVersionMatches(s.number, s.versionID, served) {
		return errors.New("skill_version_mismatch")
	}
	if item["validation_status"] == "candidate" {
		if s.number > 0 {
			return nil
		}
		if s.pin.Version > 0 && s.pin.VersionID != "" && s.pin == served && item["resolution_mode"] == "hub" {
			return errLegacyCandidate
		}
		return errors.New("skill_no_approved_version")
	}
	if s.pin.SkillID == "" {
		kept, err := s.store.Pin(s.sid, served)
		if err == nil && !pinMatches(kept, served) {
			return changedErr(kept, served)
		}
		return nil // As before, an unavailable pin store does not prevent loading an approval.
	}
	if pinMatches(s.pin, served) {
		return nil
	}
	return s.approvalMismatch(served)
}

func (s skillSelection) approvalMismatch(served host.SkillPin) error {
	if s.number == 0 && s.pin.Version == 0 && versionIDRx.MatchString(s.pin.VersionID) {
		return errResolvePinnedID
	}
	if s.pin.Version == served.Version {
		delete(loadedSkills, pinRef(s.pin))
	}
	if s.number == 0 {
		return changedErr(s.pin, served)
	}
	if isLiveCandidatePin(s.pin) {
		return errLegacyCandidate
	}
	return fmt.Errorf("skill_version_not_session_pinned: this session is pinned to %s; requested %s@%d", pinRef(s.pin), s.id, s.number)
}

func (s skillSelection) repair(item map[string]any) error {
	served := servedPin(item)
	if served.SkillID != s.id || item["resolution_mode"] != "hub" || item["validation_status"] != "active" && item["validation_status"] != "approved" {
		return errors.New("skill_no_approved_version")
	}
	if s.number > 0 && !requestedVersionMatches(s.number, s.versionID, served) {
		return fmt.Errorf("skill_version_not_session_pinned: requested %s@%d; latest approved is %s", s.id, s.number, pinRef(served))
	}
	kept, err := s.store.PinAfterCandidate(s.sid, s.pin, served)
	if err != nil {
		return err
	}
	if !pinMatches(kept, served) {
		return changedErr(kept, served)
	}
	return nil
}

// The online hub must confirm the old pin's identity before migration.
func isLiveCandidatePin(pin host.SkillPin) bool {
	if pin.Version <= 0 || pin.VersionID == "" {
		return false
	}
	client, err := newRouterClient()
	if err != nil {
		return false
	}
	items, err := client.resolve([]string{pinRef(pin)}, "", "")
	item := items0(items)
	return err == nil && item != nil && item["error"] == nil && item["resolution_mode"] == "hub" && item["validation_status"] == "candidate" && servedPin(item) == pin
}
