package memory

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/FelixBaek/arkism/internal/crewrun"
)

// checkCrewSettings refuses a schedule or a step setting that can never work, by the rules of the runner that
// would meet it, and names the field. prev is the stored definition: what it holds already passes, so a
// workflow saved before this check can still be edited. A schedule being turned on counts as new.
func checkCrewSettings(c Crew, prev *Crew) error {
	if prev == nil {
		prev = &Crew{}
	}
	if err := checkCrewSchedule(c, prev); err != nil {
		return err
	}
	if c.Graph == nil {
		return nil
	}
	stored := map[string]CrewNode{}
	if prev.Graph != nil {
		for _, n := range prev.Graph.Nodes {
			stored[n.ID] = n
		}
	}
	for _, n := range c.Graph.Nodes {
		old := stored[n.ID]
		for _, key := range slices.Sorted(maps.Keys(n.Config)) {
			if old.Type == n.Type && old.Config[key] == n.Config[key] {
				continue
			}
			if why := crewrun.SettingProblem(n.Type, key, n.Config[key]); why != "" {
				return invalidf("graph.nodes[%s].config.%s: %s", n.ID, key, why)
			}
		}
	}
	return nil
}

// keepCrewZone is the definition c to store in place of r's. An app from before time zones sends a schedule without
// one, so the stored zone stays; an earlier version put back as it was goes back to the clock it ran on.
func keepCrewZone(ctx context.Context, tx Tx, r Record, c Crew) (Crew, error) {
	t, was := c.Trigger, r.Crew.Trigger
	if t == nil || was == nil || t.Kind != "schedule" || was.Kind != "schedule" || t.Zone != "" || was.Zone == "" {
		return c, nil
	}
	for rev := r.Revision - 1; rev >= 1 && rev > r.Revision-crewVersionsMax; rev-- {
		v, err := tx.Get(ctx, colCrewVersions, r.Scope, crewVersionID(r.ID, rev))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return c, err
		}
		if err == nil && v.Crew != nil && structuredText(*v.Crew) == structuredText(c) {
			return c, nil
		}
	}
	kept := *t
	kept.Zone = was.Zone
	c.Trigger = &kept
	return c, nil
}

func checkCrewSchedule(c Crew, prev *Crew) error {
	t, was := c.Trigger, prev.Trigger
	if t == nil || t.Kind != "schedule" {
		return nil
	}
	if was == nil {
		was = &CrewTrigger{}
	}
	if why := crewrun.CronProblem(t.Cron); why != "" && (was.Cron != t.Cron || c.Enabled && !prev.Enabled) {
		return invalidf("trigger.cron: %s", why)
	}
	if why := crewrun.ZoneProblem(t.Zone); why != "" && was.Zone != t.Zone {
		return invalidf("trigger.zone: %s", why)
	}
	return nil
}
