package main

import (
	"flag"
	"net"
	"os"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/memory"
)

type daemonOptions struct {
	DynamicsRuntimeConfig string
	DynamicsLoadConfig    string
	dynamicsPlan          *daemonDynamicsPlan
	dynamicsReaderToken   string
	DynamicsSearchConfig  string
	dynamicsSearch        *memory.NativeSearchShadowConfig
	DynamicsRepair        bool
	ReceiptCauses         bool
	WriteGate             string
	ExpectedStorage       string
	ExpectedGeneration    string
	InspectRestore        bool
	ExportSnapshot        bool
	AdoptBlobs            bool
	RestoredDump          string
	ReleaseReview         bool
	BackupExpiry          string
	AuditExpiry           string
	RewrapKeys            bool
	CollectBlobs          bool
	InitDB                bool
	SemanticIndex         string
	CheckIndexes          bool
	Recovery              bool
	Worker                bool
	MemoryReach           string
	SpaceRepair           string
	Space                 string
	SpaceRename           string
	SpaceFrom             string
	SpaceTo               string
	Consolidate           string
	DryRun                bool
	Reindex               bool
	ReindexMemory         string
	TrainReview           string
	TrainReviewExclude    string
	RecallBaseline        string
	BaselineScope         string
	LogLevel              string
	Pprof                 string
	Listen                string
}

func daemonFlags() daemonOptions {
	var cfg daemonOptions
	flag.BoolVar(&cfg.ReceiptCauses, "receipt-causes", false, "include receipt origin evidence in offline v5/v6 recovery snapshots")
	flag.StringVar(&cfg.WriteGate, "recovery-write-gate", "", "offline administrator: status|pause|resume canonical database writes")
	flag.StringVar(&cfg.ExpectedStorage, "expected-storage-identity", "", "independently verified storage identity for write gate administration")
	flag.StringVar(&cfg.ExpectedGeneration, "expected-write-generation", "", "current gate generation required for pause/resume, or paused generation required for snapshot export")
	flag.BoolVar(&cfg.InspectRestore, "inspect-restored-recovery", false, "offline administrator: inspect all-scope requests in a publication-blocked restore")
	flag.BoolVar(&cfg.ExportSnapshot, "export-recovery-snapshot", false, "offline administrator: export all-scope recovery ledger from one read-only database snapshot")
	flag.BoolVar(&cfg.AdoptBlobs, "adopt-restored-blobs", false, "verify quarantined restored files and bind to the restored DB; stopped writers required")
	flag.StringVar(&cfg.RestoredDump, "restored-dump", "", "with -adopt-restored-blobs: the dump file the database was loaded from; writes the restore manifest for a file directory copied from the old server")
	flag.BoolVar(&cfg.ReleaseReview, "release-restore-review", false, "schema owner (arkism_init): after replaying deletions, remove the restore review marker so the API can start, then exit")
	flag.StringVar(&cfg.BackupExpiry, "privacy-backup-expiry", "", "RFC3339 time of the oldest retained backup; finish privacy deletions parked before it, then exit")
	flag.StringVar(&cfg.AuditExpiry, "audit-expiry", "", "schema owner: preview|execute deleting audit events older than MEMORY_AUDIT_RETENTION_DAYS (default 30), then exit")
	flag.BoolVar(&cfg.RewrapKeys, "rewrap-keys", false, "schema owner: re-wrap every encrypted space's data key under the current KEK (MEMORY_KEK), then exit")
	flag.BoolVar(&cfg.CollectBlobs, "collect-blobs", false, "collect unreferenced blob files and abandoned temporary files; service maintenance authorization required")
	flag.BoolVar(&cfg.InitDB, "init-db", false, "create Memory collections and ordinary indexes")
	flag.StringVar(&cfg.SemanticIndex, "semantic-index", "", "create or drop the opt-in pgvector knowledge index: create|drop")
	flag.BoolVar(&cfg.CheckIndexes, "check-indexes", false, "verify the Postgres schema, search indexes and RLS are ready")
	flag.BoolVar(&cfg.Recovery, "recovery", false, "isolated deletion recovery only; loopback API or erasure-only worker")
	flag.BoolVar(&cfg.Worker, "worker", false, "run embedding worker instead of HTTP API")
	flag.StringVar(&cfg.MemoryReach, "memory-reach", "", "offline administrator: apply|revert the default memory reach (user=personal, rest=general), then exit")
	flag.StringVar(&cfg.SpaceRepair, "space-repair", "", "offline administrator: preview|execute repairing one space (-space workspace/project): orphan observations, rules of deleted memories, bundle text left on job rows; then exit")
	flag.StringVar(&cfg.Space, "space", "", "workspace/project for -space-repair")
	flag.StringVar(&cfg.SpaceRename, "space-rename", "", "offline administrator, server stopped: preview|execute moving one space (-from workspace/project) to a new project id (-to workspace/project) in one transaction; then exit")
	flag.StringVar(&cfg.SpaceFrom, "from", "", "workspace/project for -space-rename")
	flag.StringVar(&cfg.SpaceTo, "to", "", "new workspace/project for -space-rename")
	flag.StringVar(&cfg.Consolidate, "consolidate", "", "worker token: run one dream (consolidate, archive, expire) for workspace/project, workspace/project/user/agent or workspace/project/user/ (trailing slash: no agent) now and print its report as JSON; then exit")
	flag.BoolVar(&cfg.DryRun, "dry-run", false, "with -consolidate: print what the run would change and write nothing")
	flag.Func("reindex-memory", "queue only workspace/project/user/agent/memory-id, then exit", func(target string) error {
		if target == "" {
			return memory.ErrInvalid
		}
		cfg.ReindexMemory = target
		return nil
	})
	flag.BoolVar(&cfg.Reindex, "reindex", false, "queue embedding jobs for Postgres records not in the configured embedder's space, then exit")
	flag.StringVar(&cfg.TrainReview, "train-review-classifier", "", "offline: train a scope-bound review advice model and write it to this path")
	flag.StringVar(&cfg.TrainReviewExclude, "train-review-exclude", "arkism-memory-reviewer", "comma-separated reviewer principals excluded from training")
	flag.StringVar(&cfg.RecallBaseline, "recall-baseline", "", "read-only measurement: evaluation JSONL path, or self for the known-item set; prints numbers only")
	flag.StringVar(&cfg.BaselineScope, "recall-baseline-scope", "default/default/management:owner/", "workspace/project/user/agent measured by -recall-baseline")
	flag.StringVar(&cfg.LogLevel, "log-level", envLogLevel(), "debug|info|warn|error")
	flag.StringVar(&cfg.Pprof, "pprof", "", "optional loopback diagnostics listener; MEMORY_DIAGNOSTICS_TOKEN required")
	flag.StringVar(&cfg.Listen, "listen", host.DefaultListen, "HTTP listen address")
	flag.StringVar(&cfg.DynamicsRuntimeConfig, "dynamics-runtime-config", "", "explicit bounded dynamics runtime config; requires paired load config")
	flag.StringVar(&cfg.DynamicsLoadConfig, "dynamics-load-config", "", "exact offline load config bound by the dynamics runtime config")
	flag.StringVar(&cfg.DynamicsSearchConfig, "dynamics-search-config", "", "explicit HTTP API search mode config (off|shadow|dynamic|on); default off; requires both dynamics configs; legacy on requires fast_slow")
	flag.BoolVar(&cfg.DynamicsRepair, "dynamics-repair", false, "verify and release a withheld dynamics publication in every configured scope, then exit; requires both dynamics configs")
	flag.Parse()
	if cfg.ReindexMemory != "" {
		cfg.Reindex = true
	}
	return cfg
}

func validateDaemonOptions(cfg daemonOptions) (string, error) {
	standalone := os.Getenv("MEMORY_LOCAL_STANDALONE")
	checks := []func() error{func() error { return validateDaemonRecoveryFlags(cfg) }, func() error { return validateDaemonSnapshotFlags(cfg) }, func() error { return validateDaemonRuntimeOptions(cfg, standalone) }}
	for _, check := range checks {
		if err := check(); err != nil {
			return "", err
		}
	}
	if _, err := daemonMode(cfg); err != nil {
		return "", err
	}
	if _, ok := daemonScope(cfg.Consolidate); cfg.Consolidate != "" && !ok {
		return "", errConsolidateScope
	}
	return standalone, nil
}
func validateDaemonRecoveryFlags(cfg daemonOptions) error {
	if cfg.ReceiptCauses && !cfg.ExportSnapshot && !cfg.InspectRestore {
		return memory.ErrInvalid
	}
	if cfg.WriteGate == "" {
		if cfg.ExpectedStorage != "" || cfg.ExpectedGeneration != "" && !cfg.ExportSnapshot && !cfg.InspectRestore {
			return memory.ErrInvalid
		}
		return nil
	}
	count := 3
	if cfg.WriteGate == "status" {
		count = 2
	}
	if flag.NFlag() != count || flag.NArg() != 0 || cfg.ExpectedStorage == "" {
		return memory.ErrInvalid
	}
	if cfg.WriteGate == "status" && cfg.ExpectedGeneration != "" || cfg.WriteGate != "status" && cfg.ExpectedGeneration == "" {
		return memory.ErrInvalid
	}
	return nil
}
func validateDaemonSnapshotFlags(cfg daemonOptions) error {
	if !cfg.ExportSnapshot && !cfg.InspectRestore {
		return nil
	}
	count := 1
	if cfg.ReceiptCauses {
		count++
	}
	if cfg.ExpectedGeneration != "" {
		count++
	}
	if flag.NFlag() != count || flag.NArg() != 0 {
		return memory.ErrInvalid
	}
	info, err := os.Stdout.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice != 0 {
		return memory.ErrInvalid
	}
	return nil
}
func daemonLoopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	return err == nil && ip != nil && ip.IsLoopback()
}
func validateDaemonRuntimeOptions(cfg daemonOptions, standalone string) error {
	if standalone != "" && standalone != "true" {
		return memory.ErrInvalid
	}
	if standalone == "true" && !cfg.Worker && !daemonLoopback(cfg.Listen) {
		return memory.ErrInvalid
	}
	if cfg.RestoredDump != "" && !cfg.AdoptBlobs {
		return daemonUsageError{"-restored-dump is used only with -adopt-restored-blobs"}
	}
	if cfg.Recovery && (!daemonLoopback(cfg.Listen) || cfg.InitDB || cfg.CheckIndexes) || (cfg.Space != "") != (cfg.SpaceRepair != "") ||
		(cfg.SpaceFrom != "" || cfg.SpaceTo != "") != (cfg.SpaceRename != "") || cfg.DryRun && cfg.Consolidate == "" {
		return memory.ErrInvalid
	}
	return validateDaemonDynamicsOptions(cfg)
}
func (cfg daemonOptions) usesWorkerToken() bool {
	return cfg.TrainReview != "" || cfg.Worker || cfg.CollectBlobs || cfg.AdoptBlobs || cfg.Reindex || cfg.BackupExpiry != "" || cfg.MemoryReach != "" || cfg.DynamicsRepair || cfg.Consolidate != ""
}
func snapshotDaemonMode(mode string) bool {
	return mode == "WriteGate" || mode == "ExportSnapshot" || mode == "InspectRestore"
}
func daemonMode(cfg daemonOptions) (string, error) {
	modes := []struct {
		name string
		on   bool
	}{
		{"WriteGate", cfg.WriteGate != ""},
		{"ExportSnapshot", cfg.ExportSnapshot},
		{"InspectRestore", cfg.InspectRestore},
		{"RecallBaseline", cfg.RecallBaseline != ""},
		{"TrainReview", cfg.TrainReview != ""},
		{"InitDB", cfg.InitDB},
		{"SemanticIndex", cfg.SemanticIndex != ""},
		{"CheckIndexes", cfg.CheckIndexes},
		{"MemoryReach", cfg.MemoryReach != ""},
		{"SpaceRepair", cfg.SpaceRepair != ""},
		{"SpaceRename", cfg.SpaceRename != ""},
		{"BackupExpiry", cfg.BackupExpiry != ""},
		{"AuditExpiry", cfg.AuditExpiry != ""},
		{"RewrapKeys", cfg.RewrapKeys},
		{"CollectBlobs", cfg.CollectBlobs},
		{"AdoptBlobs", cfg.AdoptBlobs},
		{"ReleaseReview", cfg.ReleaseReview},
		{"Reindex", cfg.Reindex},
		{"DynamicsRepair", cfg.DynamicsRepair},
		{"Consolidate", cfg.Consolidate != ""},
		{"Worker", cfg.Worker},
	}
	selected := "HTTP"
	for _, mode := range modes {
		if !mode.on {
			continue
		}
		if selected != "HTTP" {
			return "", memory.ErrInvalid
		}
		selected = mode.name
	}
	if cfg.Recovery && selected != "HTTP" && selected != "Worker" {
		return "", memory.ErrInvalid
	}
	return selected, nil
}
