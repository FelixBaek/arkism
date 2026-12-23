package capture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/FelixBaek/arkism/internal/host"
)

// instRecord names the agents the installer has connected on this computer. It tells an agent
// installed later from one whose Arkism entries the user took out by hand.
func instRecord(userRoot string) string {
	return filepath.Join(userRoot, ".config", "arkism", "seen-agents.json")
}

// connectNewAgents connects the agents that are not in the record yet: installed since, or skipped
// until now. Its summary names every agent in the record, and is nil when there was nothing to do.
// It does nothing before the first install or after an uninstall.
func connectNewAgents(userRoot, roaming, local string) (summary host.Obj, notes []string, err error) {
	if userRoot, roaming, local, err = instRoots(userRoot, roaming, local); err != nil {
		return nil, nil, err
	}
	raw, err := os.ReadFile(instRecord(userRoot))
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	var known []any
	if err == nil {
		err = json.Unmarshal(raw, &known)
	}
	if err != nil {
		return nil, nil, err
	}
	folder := filepath.Join(userRoot, ".config", "arkism")
	s := newInstSaver(folder, "")
	for _, a := range instAgents(userRoot, roaming, local, filepath.Join(folder, instClient)) {
		if a.present && !slices.Contains(known, any(a.id)) {
			s.connect(a)
		}
	}
	added := s.agents
	if len(added) == 0 && len(s.skipped) == 0 {
		return nil, nil, nil
	}
	s.agents = append(known, added...)
	if len(added) > 0 {
		metric(kv("event", "agents_connected"), kv("agents", added), kv("skipped", len(s.skipped)))
		err = atomicWrite(instRecord(userRoot), dumps(s.agents))
	}
	return s.summary(), s.notes, err
}
