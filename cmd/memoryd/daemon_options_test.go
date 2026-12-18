package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/memory"
)

func TestDaemonModesAreExplicitAndMutuallyExclusive(t *testing.T) {
	modes := []struct {
		name string
		cfg  daemonOptions
	}{
		{"HTTP", daemonOptions{}}, {"Worker", daemonOptions{Worker: true}}, {"InitDB", daemonOptions{InitDB: true}},
		{"WriteGate", daemonOptions{WriteGate: "status"}}, {"ExportSnapshot", daemonOptions{ExportSnapshot: true}}, {"InspectRestore", daemonOptions{InspectRestore: true}},
		{"RecallBaseline", daemonOptions{RecallBaseline: "self"}}, {"TrainReview", daemonOptions{TrainReview: "model.json"}}, {"SemanticIndex", daemonOptions{SemanticIndex: "create"}}, {"CheckIndexes", daemonOptions{CheckIndexes: true}},
		{"MemoryReach", daemonOptions{MemoryReach: "apply"}}, {"SpaceRepair", daemonOptions{SpaceRepair: "preview", Space: "ws/proj"}}, {"SpaceRename", daemonOptions{SpaceRename: "preview", SpaceFrom: "ws/a", SpaceTo: "ws/b"}}, {"BackupExpiry", daemonOptions{BackupExpiry: "2026-10-21T00:00:00Z"}}, {"AuditExpiry", daemonOptions{AuditExpiry: "preview"}}, {"RewrapKeys", daemonOptions{RewrapKeys: true}},
		{"CollectBlobs", daemonOptions{CollectBlobs: true}}, {"AdoptBlobs", daemonOptions{AdoptBlobs: true}}, {"ReleaseReview", daemonOptions{ReleaseReview: true}}, {"Reindex", daemonOptions{Reindex: true}}, {"DynamicsRepair", daemonOptions{DynamicsRepair: true}},
		{"Consolidate", daemonOptions{Consolidate: "ws/proj", DryRun: true}},
	}
	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			mode, e := daemonMode(tc.cfg)
			if e != nil || mode != tc.name {
				t.Fatal(mode, e)
			}
			cfg := tc.cfg
			cfg.Recovery = true
			_, e = daemonMode(cfg)
			if (e == nil) != (tc.name == "HTTP" || tc.name == "Worker") {
				t.Fatal("recovery mode", e)
			}
			if tc.name != "HTTP" && tc.name != "Worker" {
				cfg = tc.cfg
				cfg.Worker = true
				if _, e = daemonMode(cfg); e == nil {
					t.Fatal("ambiguous worker mode accepted")
				}
			}
		})
	}
	if _, e := daemonMode(daemonOptions{ExportSnapshot: true, InspectRestore: true}); e == nil {
		t.Fatal("ambiguous snapshot modes accepted")
	}
}
func TestDaemonLocalAndRecoveryLoopback(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8091", "[::1]:8091"} {
		if e := validateDaemonRuntimeOptions(daemonOptions{Listen: address}, "true"); e != nil {
			t.Fatal(address, e)
		}
	}
	for _, address := range []string{"0.0.0.0:8091", ":8091", "remote:8091", "127.0.0.1"} {
		if validateDaemonRuntimeOptions(daemonOptions{Listen: address, Recovery: true}, "") == nil {
			t.Fatal(address)
		}
	}
	if validateDaemonRuntimeOptions(daemonOptions{Listen: "127.0.0.1:8091"}, "yes") == nil {
		t.Fatal("ambiguous standalone flag")
	}
	if validateDaemonRuntimeOptions(daemonOptions{Listen: "127.0.0.1:8091", Space: "ws/proj"}, "") == nil {
		t.Fatal("-space without -space-repair accepted")
	}
	if validateDaemonRuntimeOptions(daemonOptions{Listen: "127.0.0.1:8091", SpaceTo: "ws/b"}, "") == nil {
		t.Fatal("-to without -space-rename accepted")
	}
	if validateDaemonRuntimeOptions(daemonOptions{Listen: "127.0.0.1:8091", DryRun: true}, "") == nil {
		t.Fatal("-dry-run without -consolidate accepted")
	}
	if !(daemonOptions{Consolidate: "ws/proj"}).usesWorkerToken() {
		t.Fatal("-consolidate runs without the worker token")
	}
}

func TestDaemonConsolidateScope(t *testing.T) {
	for raw, ok := range map[string]bool{"ws/proj": true, "ws/proj/u/a": true, "ws/proj//": true, "ws": false, "/proj": false, "ws/proj/u": false, "a/b/c/d/e": false} {
		if _, got := daemonScope(raw); got != ok {
			t.Error(raw, got)
		}
	}
}

func TestDaemonConsolidateScopeErrorNamesAcceptedForms(t *testing.T) {
	_, err := validateDaemonOptions(daemonOptions{Consolidate: "ws/proj/user"})
	if !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("three-part scope accepted: %v", err)
	}
	message := daemonFailureMessage(err)
	for _, want := range []string{"workspace/project ", "workspace/project/user/agent", "workspace/project/user/ ", "trailing slash"} {
		if !strings.Contains(message, want) {
			t.Errorf("message %q lacks %q", message, want)
		}
	}
	if got := daemonFailureMessage(errors.New("postgres://user:pw@host/db refused")); strings.Contains(got, "postgres") {
		t.Errorf("raw error leaked: %q", got)
	}
	if _, err := validateDaemonOptions(daemonOptions{Consolidate: "ws/proj/user/"}); err != nil {
		t.Errorf("trailing-slash user scope refused: %v", err)
	}
}

// Each state a restore leaves behind names the command that clears it, and
// keeps the raw error out of the log.
func TestDaemonRestoreFailuresNameTheNextCommand(t *testing.T) {
	for err, want := range map[error]string{
		memory.ErrBlobStoreOtherDatabase:     "memoryd --adopt-restored-blobs --restored-dump",
		memory.ErrRestoredBlobsPending:       "memoryd --adopt-restored-blobs",
		memory.ErrRecoveryWritesPaused:       "--recovery-write-gate resume",
		memory.ErrRestoreReviewPending:       "memoryd --release-restore-review",
		memory.ErrNativeRestoreReviewPending: "native recovery",
	} {
		wrapped := fmt.Errorf("postgres://user:pw@host/db: %w", err)
		got := daemonFailureMessage(wrapped)
		if !strings.Contains(got, want) || strings.Contains(got, "postgres://") || strings.Contains(got, "raw errors suppressed") {
			t.Errorf("%v: %q", err, got)
		}
		if !errors.Is(err, memory.ErrUnavailable) {
			t.Errorf("%v no longer reads as unavailable", err)
		}
	}
	if got := daemonFailureMessage(memory.ErrUnavailable); !strings.Contains(got, "raw errors suppressed") {
		t.Errorf("plain failure: %q", got)
	}
	var usage daemonUsageError
	if err := validateDaemonRuntimeOptions(daemonOptions{Listen: "127.0.0.1:8091", RestoredDump: "dump"}, ""); !errors.As(err, &usage) {
		t.Errorf("-restored-dump without -adopt-restored-blobs: %v", err)
	}
	if err := validateDaemonRuntimeOptions(daemonOptions{Listen: "127.0.0.1:8091", RestoredDump: "dump", AdoptBlobs: true}, ""); err != nil {
		t.Errorf("-restored-dump with -adopt-restored-blobs: %v", err)
	}
}
