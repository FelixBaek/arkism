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
// ARKISM_SESSION_ID), else this process's own thread.
func routerSessionKey() string {
	if sid := routerSessions().AgentSession(); sid != "" {
		return sid
	}
	return "mcp:" + sessionThread
}

// skillFits refuses a skill this runtime is marked unable to run (route_skills already leaves
// it out) and a skill body over the load budget instead of truncating it.
func skillFits(item map[string]any) error {
	if routerRuntime != "" && orMap(item["compatibility"])[routerRuntime] == "unsupported" {
		return fmt.Errorf("skill_unsupported_runtime: %s@%s is marked unsupported on %s; not loaded",
			pyStr(item["skill_id"]), pyStr(item["resolved_version"]), routerRuntime)
	}
	if n := host.Len(str(item["instructions"])); n > host.SkillMaxChars {
		return fmt.Errorf("skill_too_large: %s@%s is %d chars, over the %d-char load budget (ARKISM_SKILL_MAX_CHARS); not loaded, a partial skill is riskier than none",
			pyStr(item["skill_id"]), pyStr(item["resolved_version"]), n, host.SkillMaxChars)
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
	store, sid := routerSessions(), routerSessionKey()
	pin, pinned := store.SkillPin(sid, id)
	target := skillID
	if number == 0 && pinned && pin.Version > 0 {
		target = pinRef(pin)
	}
	legacyCandidate := errors.New("legacy candidate session pin")
	changedPin := errors.New("resolve original session version")
	accept := func(item map[string]any) error {
		served := servedPin(item)
		if served.SkillID != id || !requestedVersionMatches(number, expectedID, served) {
			return errors.New("skill_version_mismatch")
		}
		if item["validation_status"] == "candidate" {
			if number > 0 {
				return nil
			}
			if pinned && pin.Version > 0 && pin.VersionID != "" && pin == served && item["resolution_mode"] == "hub" {
				return legacyCandidate
			}
			return errors.New("skill_no_approved_version")
		}
		if !pinned {
			kept, err := store.Pin(sid, served)
			if err == nil && !pinMatches(kept, served) {
				return changedErr(kept, served)
			}
			return nil
		}
		if pinMatches(pin, served) {
			return nil
		}
		if number == 0 && pin.Version == 0 && versionIDRx.MatchString(pin.VersionID) {
			return changedPin
		}
		if pin.Version == served.Version {
			delete(loadedSkills, pinRef(pin))
		}
		if number > 0 {
			if isLiveCandidatePin(pin) {
				return legacyCandidate
			}
			return fmt.Errorf("skill_version_not_session_pinned: this session is pinned to %s; requested %s@%d", pinRef(pin), id, number)
		}
		return changedErr(pin, served)
	}
	out, err := loadSkillResolvedHub(target, "", accept)
	if errors.Is(err, changedPin) {
		target, err = numberedVersionRef(pin.VersionID)
		if err == nil {
			expectedID = pin.VersionID
			out, err = loadSkillResolvedHub(target, "", accept)
		}
	}
	if errors.Is(err, legacyCandidate) {
		return loadSkillResolvedHub(id+"@latest-approved", "", func(item map[string]any) error {
			served := servedPin(item)
			if served.SkillID != id || item["resolution_mode"] != "hub" || item["validation_status"] != "active" && item["validation_status"] != "approved" {
				return errors.New("skill_no_approved_version")
			}
			if number > 0 && !requestedVersionMatches(number, expectedID, served) {
				return fmt.Errorf("skill_version_not_session_pinned: requested %s; latest approved is %s", skillID, pinRef(served))
			}
			kept, err := store.PinAfterCandidate(sid, pin, served)
			if err != nil {
				return err
			}
			if !pinMatches(kept, served) {
				return changedErr(kept, served)
			}
			return nil
		})
	}
	if err != nil && pinned && number == 0 {
		return nil, fmt.Errorf("skill_pinned_version_unavailable: this session is pinned to %s: %w", pinRef(pin), err)
	}
	return out, err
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
