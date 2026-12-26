package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

func runDaemonWriteGate(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	op, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	status, err := pg.ManageRecoveryWrites(op, cfg.WriteGate, cfg.ExpectedStorage, cfg.ExpectedGeneration)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(status)
}

func runDaemonRecallBaseline(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	if flag.NFlag() > 2 || flag.NArg() != 0 || cfg.Worker || cfg.Recovery || cfg.InitDB {
		return memory.ErrInvalid // a measurement never shares a run with a writing mode
	}
	return runRecallBaseline(ctx, pg, cfg.RecallBaseline, cfg.BaselineScope)
}

func runDaemonInitDB(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	op, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return pg.Init(op)
}

func runDaemonSemanticIndex(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	if cfg.SemanticIndex != "create" && cfg.SemanticIndex != "drop" || os.Getenv("MEMORY_SEMANTIC_RETRIEVAL") != "1" {
		return memory.ErrInvalid
	}
	op, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return pg.InitSemanticIndex(op, cfg.SemanticIndex == "create")
}

func runDaemonCheckIndexes(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	return pg.SearchReady(ctx)
}

func runDaemonMemoryReach(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	if cfg.MemoryReach != "apply" && cfg.MemoryReach != "revert" {
		return memory.ErrInvalid
	}
	changed, err := pg.MigrateMemoryReach(ctx, cfg.MemoryReach == "revert")
	fmt.Printf("{\"changed\":%d,\"direction\":%q}\n", changed, cfg.MemoryReach)
	return err
}

// runDaemonSpaceRepair previews unless told to execute; the report goes to stdout as JSON.
func runDaemonSpaceRepair(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	space, ok := daemonSpace(cfg.Space)
	if cfg.SpaceRepair != "preview" && cfg.SpaceRepair != "execute" || !ok {
		return memory.ErrInvalid
	}
	svc := &memory.Service{Repo: pg}
	op, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	report, err := svc.RepairSpace(op, space, cfg.SpaceRepair == "execute")
	return printDaemonReport(report, err)
}

// runDaemonSpaceRename previews unless told to execute; a rename that can be or was done is reported on stdout as JSON.
// It has no time limit: a big space takes long, and stopping it undoes everything.
func runDaemonSpaceRename(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	from, okFrom := daemonSpace(cfg.SpaceFrom)
	to, okTo := daemonSpace(cfg.SpaceTo)
	if cfg.SpaceRename != "preview" && cfg.SpaceRename != "execute" || !okFrom || !okTo {
		return memory.ErrInvalid
	}
	svc := &memory.Service{Repo: pg}
	if err := configureSealingKeys(svc); err != nil {
		return err
	}
	report, err := svc.MoveSpace(ctx, from, to, cfg.SpaceRename == "execute")
	switch {
	case err == nil:
		return printDaemonReport(report, nil)
	case errors.Is(err, memory.ErrNotFound):
		return daemonUsageError{"-from names no space: nothing is kept under this project id"}
	case errors.Is(err, memory.ErrHandleTaken):
		return daemonUsageError{"-to is in use, or was before: choose another project id"}
	case errors.Is(err, memory.ErrConflict):
		return daemonUsageError{"-from names a space with a job still running; with the server stopped, wait until its lease ends and run this again"}
	}
	return during("the space rename, which changed nothing", err)
}

// runDaemonConsolidate runs (or with -dry-run plans) one dream for the -consolidate scope with the
// worker token and prints the report as JSON.
func runDaemonConsolidate(ctx context.Context, svc *memory.Service, cfg daemonOptions) error {
	scope, ok := daemonScope(cfg.Consolidate)
	if !ok {
		return errConsolidateScope
	}
	op, cancel := context.WithTimeout(ctx, 30*time.Minute) // a whole space runs each of its user scopes too
	defer cancel()
	report, err := svc.Consolidate(op, os.Getenv("MEMORY_WORKER_TOKEN"), scope, cfg.DryRun)
	return printDaemonReport(report, err)
}

// errConsolidateScope names the accepted -consolidate forms. The three-part form is refused on purpose,
// so a user scope always states its agent, even an empty one (the trailing slash).
var errConsolidateScope = daemonUsageError{"-consolidate takes workspace/project (the whole space), workspace/project/user/agent (one agent) or workspace/project/user/ (the user's own scope with no agent: keep the trailing slash); workspace/project/user without the trailing slash is refused"}

// daemonUsageError is a fixed, secret-free message about a malformed flag. main prints it in place of
// the generic failure line; errors.Is(err, memory.ErrInvalid) still holds.
type daemonUsageError struct{ message string }

func (e daemonUsageError) Error() string { return e.message }
func (daemonUsageError) Unwrap() error   { return memory.ErrInvalid }

// daemonScope reads workspace/project or workspace/project/user/agent (the agent may be empty).
func daemonScope(raw string) (memory.Scope, bool) {
	parts := strings.Split(raw, "/")
	switch len(parts) {
	case 2:
		return memory.Scope{WorkspaceID: parts[0], ProjectID: parts[1]}, parts[0] != "" && parts[1] != ""
	case 4:
		return memory.Scope{WorkspaceID: parts[0], ProjectID: parts[1], UserID: parts[2], AgentID: parts[3]}, parts[0] != "" && parts[1] != ""
	}
	return memory.Scope{}, false
}

// daemonSpace reads a workspace/project flag value.
func daemonSpace(raw string) (memory.Scope, bool) {
	workspace, project, ok := strings.Cut(raw, "/")
	return memory.Scope{WorkspaceID: workspace, ProjectID: project}, ok && !strings.Contains(project, "/")
}

func printDaemonReport(report any, err error) error {
	if e := json.NewEncoder(os.Stdout).Encode(report); err == nil {
		err = e
	}
	return err
}

func runDaemonBackupExpiry(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	oldest, err := time.Parse(time.RFC3339, cfg.BackupExpiry)
	if err != nil {
		return memory.ErrInvalid
	}
	auth, err := configuredAuthorizer(pg, standalone)
	if err != nil {
		return err
	}
	svc := &memory.Service{Repo: pg, Auth: auth}
	op, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	advanced, err := svc.ExpirePrivacyBackups(op, os.Getenv("MEMORY_WORKER_TOKEN"), oldest)
	fmt.Printf("{\"advanced\":%d}\n", advanced) // rows past a failed one still advanced
	return err
}

func runDaemonSnapshot(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	op, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var data []byte
	var err error
	if cfg.ReceiptCauses {
		data, err = pg.RecoveryReviewSnapshot(op, cfg.InspectRestore, cfg.ExpectedGeneration)
	} else if cfg.ExpectedGeneration != "" {
		data, err = pg.RecoverySnapshotAtWriteGate(op, cfg.InspectRestore, cfg.ExpectedGeneration)
	} else if cfg.InspectRestore {
		data, err = pg.InspectRestoredRecovery(op)
	} else {
		data, err = pg.ExportRecoverySnapshot(op)
	}
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(data)
	return err
}

func runDaemonBlobs(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	auth, err := configuredAuthorizer(pg, standalone)
	if err != nil {
		return err
	}
	objects, err := memory.BlobObjectStoreFromEnv()
	if err != nil {
		return err
	}
	svc := &memory.Service{Repo: pg, Auth: auth, BlobDirectory: os.Getenv("MEMORY_BLOB_DIRECTORY"), BlobObjects: objects}
	if cfg.AdoptBlobs {
		if cfg.RestoredDump != "" {
			if err = svc.PrepareRestoredBlobs(ctx, os.Getenv("MEMORY_WORKER_TOKEN"), cfg.RestoredDump); err != nil {
				return err
			}
		}
		if err = svc.AdoptRestoredBlobs(ctx, os.Getenv("MEMORY_WORKER_TOKEN")); err != nil {
			return err
		}
		fmt.Println("restored file inventory bound; publication blocked pending deletion and expiry review")
		return nil
	}
	op, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	result, err := svc.CollectBlobGarbage(op, os.Getenv("MEMORY_WORKER_TOKEN"))
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func runDaemonMaintenance(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) (bool, error) {
	mode, err := daemonMode(cfg)
	if err != nil {
		return true, err
	}
	switch mode {
	case "WriteGate":
		return true, runDaemonWriteGate(ctx, pg, cfg, standalone)
	case "TrainReview":
		return true, runTrainReviewClassifier(ctx, pg, cfg.TrainReview, cfg.BaselineScope, cfg.TrainReviewExclude)
	case "RecallBaseline":
		return true, runDaemonRecallBaseline(ctx, pg, cfg, standalone)
	case "InitDB":
		return true, runDaemonInitDB(ctx, pg, cfg, standalone)
	case "SemanticIndex":
		return true, runDaemonSemanticIndex(ctx, pg, cfg, standalone)
	case "CheckIndexes":
		return true, runDaemonCheckIndexes(ctx, pg, cfg, standalone)
	case "MemoryReach":
		return true, runDaemonMemoryReach(ctx, pg, cfg, standalone)
	case "SpaceRepair":
		return true, runDaemonSpaceRepair(ctx, pg, cfg, standalone)
	case "SpaceRename":
		return true, runDaemonSpaceRename(ctx, pg, cfg, standalone)
	case "BackupExpiry":
		return true, runDaemonBackupExpiry(ctx, pg, cfg, standalone)
	case "AuditExpiry":
		return true, runDaemonAuditExpiry(ctx, pg, cfg, standalone)
	case "RewrapKeys":
		return true, runDaemonRewrapKeys(ctx, pg, cfg, standalone)
	case "ExportSnapshot", "InspectRestore":
		return true, runDaemonSnapshot(ctx, pg, cfg, standalone)
	case "CollectBlobs", "AdoptBlobs":
		return true, during("the stored files", runDaemonBlobs(ctx, pg, cfg, standalone), "MEMORY_WORKER_TOKEN", "MEMORY_BLOB_DIRECTORY")
	case "ReleaseReview":
		return true, runDaemonReleaseReview(ctx, pg)
	case "DynamicsRepair":
		return true, runDaemonDynamicsRepair(ctx, pg, cfg, standalone)
	}
	return false, nil
}

func runDaemonDynamicsRepair(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	auth, err := configuredAuthorizer(pg, standalone)
	if err != nil {
		return err
	}
	svc := &memory.Service{Repo: pg, Auth: auth}
	if err = configureDaemonDynamics(ctx, svc, cfg); err != nil {
		return err
	}
	op, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return daemonDynamicsRepairRound(op, svc, os.Getenv("MEMORY_WORKER_TOKEN"), cfg.dynamicsPlan, os.Stdout)
}

type daemonDynamicsRepairer interface {
	RepairDynamicsPublication(context.Context, string, memory.Scope) error
}

// daemonDynamicsRepairRound reports one line per configured scope. ErrConflict means
// nothing was released (no hold, a live lease or a pending purge); any other failure stops.
func daemonDynamicsRepairRound(ctx context.Context, r daemonDynamicsRepairer, token string, plan *daemonDynamicsPlan, out io.Writer) error {
	if plan == nil || len(plan.config.Scopes) == 0 {
		return memory.ErrInvalid
	}
	enc := json.NewEncoder(out)
	for _, scope := range plan.config.Scopes {
		err := r.RepairDynamicsPublication(ctx, token, scope)
		if err != nil && !errors.Is(err, memory.ErrConflict) {
			return err
		}
		if e := enc.Encode(map[string]any{"scope": scope, "released": err == nil}); e != nil {
			return e
		}
	}
	return nil
}

// runDaemonReleaseReview removes the restore review marker after the deletion
// replay (guide/backup-restore.md step 5). It runs on the schema owner's
// connection and says the server can start only when nothing else holds it back.
func runDaemonReleaseReview(ctx context.Context, pg *memory.Postgres) error {
	op, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	released := pg.ReleaseRestoreReview(op)
	if released != nil && !errors.Is(released, memory.ErrNotFound) {
		return released
	}
	if err := pg.CheckRestorePublication(op); err != nil { // its message names the next step
		if released == nil {
			fmt.Println("restore review released; the server stays closed for another reason")
		}
		return err
	}
	if released != nil {
		return released
	}
	fmt.Println("restore review released; the API and worker can start")
	return nil
}
