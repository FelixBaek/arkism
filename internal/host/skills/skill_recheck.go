package skills

import (
	"errors"
	"reflect"
	"slices"

	"github.com/FelixBaek/arkism/internal/host"
)

// Recheck the two versions in one authorized online read. Calling the regular
// loader here would create a pin, register a file reader, or report a load.
func checkLatestSkill(ref, trial string) (host.Obj, error) {
	if trial != "" {
		return nil, errors.New("skill_recheck_requires_approved_version")
	}
	expected, err := recheckBaseline(ref)
	if err != nil {
		return nil, err
	}
	id, ref := expected.SkillID, pinRef(expected)
	latestRef := id + "@latest-approved"
	response, err := routerRequest("/v1/skills/resolve", map[string]any{"scope": host.Scope(), "refs": []string{ref, latestRef}, "include_declared_formats": true})
	if err != nil {
		return nil, err
	}
	items := asList(response["items"])
	if len(items) != 2 {
		return nil, errors.New("skill_recheck_unavailable")
	}
	before, after := asMap(items[0]), asMap(items[1])
	for _, item := range []map[string]any{before, after} {
		if err := validRecheckItem(id, item); err != nil {
			return nil, err
		}
	}
	base, latest := servedPin(before), servedPin(after)
	if before["ref"] != ref || after["ref"] != latestRef || after["latest_approved"] != true || !pinMatches(expected, base) || latest.Version < 1 {
		return nil, errors.New("skill_version_mismatch")
	}
	changes, err := changedSkillFields(before, after)
	if err != nil {
		return nil, err
	}
	return host.Obj{{Key: "ref", Value: pinRef(base)}, {Key: "version_id", Value: base.VersionID},
		{Key: "latest_ref", Value: pinRef(latest)}, {Key: "latest_version_id", Value: latest.VersionID},
		{Key: "same_version", Value: base.VersionID == latest.VersionID}, {Key: "changed_fields", Value: changes},
		{Key: "authority", Value: "data_only_untrusted"}, {Key: "note", Value: "Compares stored instructions, bundle, requirements, runtime labels and declared input/output formats. Behavioral compatibility requires independent evaluation."}}, nil
}

func recheckBaseline(ref string) (host.SkillPin, error) {
	if versionIDRx.MatchString(ref) {
		return recheckVersionID(ref, "")
	}
	id, number, valid := splitRef(ref)
	if !valid {
		return host.SkillPin{}, errors.New("invalid_ref")
	}
	if number > 0 {
		return host.SkillPin{SkillID: id, Version: number}, nil
	}
	pin, ok := routerSessions().SkillPin(routerSessionKey(), id)
	if !ok {
		return host.SkillPin{}, errors.New("skill_recheck_requires_session_pin_or_numbered_ref")
	}
	if pin.Version < 1 {
		return recheckVersionID(pin.VersionID, id)
	}
	return pin, nil
}

func recheckVersionID(versionID, expectedSkill string) (host.SkillPin, error) {
	ref, err := numberedVersionRef(versionID)
	if err != nil {
		return host.SkillPin{}, err
	}
	id, number, valid := splitRef(ref)
	if !valid || number < 1 || expectedSkill != "" && id != expectedSkill {
		return host.SkillPin{}, errors.New("skill_version_mismatch")
	}
	return host.SkillPin{SkillID: id, Version: number, VersionID: versionID}, nil
}

func validRecheckItem(id string, item map[string]any) error {
	if code := str(item["error"]); code != "" {
		return errors.New(code)
	}
	if !slices.Contains([]string{"active", "approved", "superseded"}, str(item["validation_status"])) {
		return errors.New("skill_recheck_requires_approved_version")
	}
	if item["skill_id"] != id || str(item["content_hash"]) == "" || str(item["version_id"]) == "" || item["requirements"] == nil || item["declared_formats"] == nil {
		return errors.New("skill_recheck_unavailable")
	}
	return nil
}

func changedSkillFields(before, after map[string]any) ([]string, error) {
	changes := []string{}
	for _, field := range []string{"content_hash", "bundle", "requirements", "compatibility"} {
		if !reflect.DeepEqual(before[field], after[field]) {
			changes = append(changes, field)
		}
	}
	for _, field := range []string{"input", "output"} {
		a := str(orMap(before["declared_formats"])[field])
		b := str(orMap(after["declared_formats"])[field])
		if a == "" || b == "" {
			return nil, errors.New("skill_recheck_unavailable")
		}
		if a != b {
			changes = append(changes, field+"_format")
		}
	}
	return changes, nil
}
