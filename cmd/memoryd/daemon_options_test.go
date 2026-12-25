package main

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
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

// A stopped start names what to fix, in fixed words: the step, the class of cause and the setting, never a value.
func TestDaemonStartupFailuresNameTheSetting(t *testing.T) {
	secret := "postgres://user:pw@host/db"
	for _, c := range []struct {
		name string
		err  error
		want []string
	}{
		{"step", during("the listen address", fmt.Errorf("listen %s: %w", secret, syscall.EADDRINUSE), "-listen"), []string{"the listen address", "already in use", "check -listen"}},
		{"named in the text", during("the reranker settings", fmt.Errorf("ARKISM_RERANK_FALLBACK %s: %w", secret, memory.ErrInvalid), "ARKISM_RERANK_URL"), []string{"missing or not allowed", "check ARKISM_RERANK_FALLBACK"}},
		{"store", during("the database", &memory.StoreProblem{Problem: "PostgreSQL refused the user"}), []string{"memoryd stopped: PostgreSQL refused the user"}},
		{"no step", fmt.Errorf("%s: %w", secret, os.ErrPermission), []string{"configuration or dependency failure", "permission denied"}},
	} {
		got := daemonFailureMessage(c.err)
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q lacks %q", c.name, got, want)
			}
		}
		if strings.Contains(got, "pw@") || strings.Contains(got, "ARKISM_RERANK_URL") {
			t.Errorf("%s: leaked or misnamed: %q", c.name, got)
		}
	}
	if during("anything", nil) != nil {
		t.Error("a nil error became a failure")
	}
}

// Without a variable of its own, what seals webhook secrets or connector grants is derived from the
// session-archive key, and a server that gets the variable later opens what it sealed before.
func TestSealingKeysComeFromTheirVariableOrTheArchiveKey(t *testing.T) {
	archive, own := []byte(strings.Repeat("a", 32)), []byte(strings.Repeat("o", 32))
	names := []string{"MEMORY_SESSION_ARCHIVE_KEY", "MEMORY_WEBHOOK_KEY", "MEMORY_CONNECTOR_KEY"}
	for i, k := range []struct {
		name   string
		derive func([]byte) ([]byte, error)
		keys   func(*memory.Service) (key, before []byte)
	}{
		{names[1], memory.DeriveWebhookKey, func(s *memory.Service) ([]byte, []byte) { return s.WebhookKey, s.WebhookKeyBefore }},
		{names[2], memory.DeriveConnectorKey, func(s *memory.Service) ([]byte, []byte) { return s.ConnectorKey, s.ConnectorKeyBefore }},
	} {
		derived, err := k.derive(archive)
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range map[string]struct{ archive, variable, wantKey, wantBefore []byte }{
			"neither":         {},
			"the archive key": {archive: archive, wantKey: derived},
			"the variable":    {variable: own, wantKey: own},
			"both":            {archive: archive, variable: own, wantKey: own, wantBefore: derived},
		} {
			t.Setenv(names[0], hex.EncodeToString(c.archive))
			t.Setenv(names[2-i], "") // the other key has nothing to do with it
			t.Setenv(k.name, hex.EncodeToString(c.variable))
			svc := &memory.Service{}
			err := configureSealingKeys(svc)
			if key, before := k.keys(svc); err != nil || !bytes.Equal(svc.SessionArchiveKey, c.archive) || !bytes.Equal(key, c.wantKey) || !bytes.Equal(before, c.wantBefore) {
				t.Errorf("%s, %s: %v %x %x", k.name, name, err, key, before)
			}
		}
		t.Setenv(names[0], hex.EncodeToString(archive))
		t.Setenv(k.name, "short")
		if err := configureSealingKeys(&memory.Service{}); !errors.Is(err, memory.ErrInvalid) || !strings.Contains(err.Error(), k.name) {
			t.Error("a bad key was replaced by the derived one", k.name, err)
		}
		t.Setenv(k.name, "")
	}
}

func TestDaemonSettingsErrorsNameTheVariable(t *testing.T) {
	for name, c := range map[string]struct {
		value string
		read  func() error
	}{
		"MEMORY_DATABASE_URL":               {"", func() error { _, err := configuredStore(); return err }},
		"MEMORY_STORE":                      {"sqlite", func() error { _, err := configuredStore(); return err }},
		"MEMORY_EMBEDDER":                   {"typo", func() error { _, err := explicitEmbedder(false); return err }},
		"MEMORY_WEBHOOK_KEY":                {"short", func() error { _, err := hexKeyFromEnv("MEMORY_WEBHOOK_KEY"); return err }},
		"MEMORY_CAPTURE_GATE_BUDGET":        {"1h", func() error { _, _, err := captureGateFromEnv(); return err }},
		"ARKISM_REFLECT_PASSAGES":           {"many", func() error { _, err := reflectPassagesFromEnv(); return err }},
		"ARKISM_REFLECT_REREAD_DAILY_LIMIT": {"none", func() error { _, _, err := dailyLimitsFromEnv(); return err }},
		"MEMORY_MODEL_DAILY_LIMIT":          {"none", func() error { _, _, err := dailyLimitsFromEnv(); return err }},
		"JEV_USD_PER_REQUEST":               {"free", func() error { _, err := costRatesFromEnv(); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, c.value)
			err := c.read()
			if !errors.Is(err, memory.ErrInvalid) {
				t.Fatalf("%q accepted: %v", c.value, err)
			}
			got := daemonFailureMessage(err)
			if !strings.Contains(got, name) || c.value != "" && strings.Contains(got, c.value) {
				t.Fatalf("message %q", got)
			}
		})
	}
}
