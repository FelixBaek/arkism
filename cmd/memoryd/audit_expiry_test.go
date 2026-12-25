package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

type fakeAuditStore struct {
	calls      []bool
	traceCalls []bool
	count      int64
	fail       error
}

func (f *fakeAuditStore) ExpireAuditEvents(_ context.Context, cutoff time.Time, execute bool) (int64, error) {
	f.calls = append(f.calls, execute)
	if f.fail != nil {
		return 0, f.fail
	}
	if time.Since(cutoff) < 29*24*time.Hour || time.Since(cutoff) > 31*24*time.Hour {
		return 0, errors.New("cutoff is not thirty days ago")
	}
	if execute {
		return f.count, nil
	}
	return f.count, nil
}

// Model call traces follow the same run; their counts are not under test here.
func (f *fakeAuditStore) ExpireLLMRequests(context.Context, time.Time, bool) (int64, error) {
	return 0, nil
}

// Retrieval traces follow last; the run must reach them.
func (f *fakeAuditStore) ExpireRetrievalTraces(_ context.Context, _ time.Time, execute bool) (int64, error) {
	f.traceCalls = append(f.traceCalls, execute)
	return 0, nil
}

func TestExpireAuditEventsPreviewsCountsAndOnlyExecuteDeletes(t *testing.T) {
	ctx := context.Background()
	t.Setenv("MEMORY_AUDIT_RETENTION_DAYS", "")
	var out bytes.Buffer
	store := &fakeAuditStore{count: 4}
	if err := expireAuditEvents(ctx, store, "preview", &out); err != nil || len(store.calls) != 1 || store.calls[0] {
		t.Fatal(err, store.calls)
	}
	if !strings.Contains(out.String(), `"mode":"preview"`) || !strings.Contains(out.String(), `"count":4,"deleted":0`) {
		t.Fatal(out.String())
	}
	out.Reset()
	store = &fakeAuditStore{count: 4}
	if err := expireAuditEvents(ctx, store, "execute", &out); err != nil || len(store.calls) != 2 || store.calls[0] || !store.calls[1] {
		t.Fatal(err, store.calls)
	}
	if !strings.Contains(out.String(), `"count":4,"deleted":4`) {
		t.Fatal(out.String())
	}
	if len(store.traceCalls) != 2 || store.traceCalls[0] || !store.traceCalls[1] || !strings.Contains(out.String(), `"rows":"retrieval traces"`) {
		t.Fatal("retrieval traces were not expired after the audit events", store.traceCalls, out.String())
	}
	for _, mode := range []string{"", "delete", "Execute"} {
		if err := expireAuditEvents(ctx, store, mode, &out); !errors.Is(err, memory.ErrInvalid) {
			t.Fatal(mode, err)
		}
	}
	t.Setenv("MEMORY_AUDIT_RETENTION_DAYS", "never")
	if err := expireAuditEvents(ctx, store, "preview", &out); !errors.Is(err, memory.ErrInvalid) {
		t.Fatal(err)
	}
	out.Reset()
	t.Setenv("MEMORY_AUDIT_RETENTION_DAYS", "0")
	store = &fakeAuditStore{count: 4}
	if err := expireAuditEvents(ctx, store, "execute", &out); err != nil || len(store.calls) != 0 || !strings.Contains(out.String(), `"disabled"`) {
		t.Fatal("retention 0 must touch nothing", err, store.calls, out.String())
	}
	t.Setenv("MEMORY_AUDIT_RETENTION_DAYS", "30")
	denied := &fakeAuditStore{fail: memory.ErrDenied}
	if err := expireAuditEvents(ctx, denied, "execute", &out); !errors.Is(err, memory.ErrDenied) || len(denied.calls) != 1 {
		t.Fatal("a store error must stop before any delete", err, denied.calls)
	}
	// A nil Postgres is refused by the store itself, through the daemon entry point.
	if err := runDaemonAuditExpiry(ctx, nil, daemonOptions{AuditExpiry: "preview"}, ""); !errors.Is(err, memory.ErrInvalid) {
		t.Fatal(err)
	}
	if handled, err := runDaemonMaintenance(ctx, nil, daemonOptions{AuditExpiry: "preview"}, ""); !handled || !errors.Is(err, memory.ErrInvalid) {
		t.Fatal(handled, err)
	}
}

func TestRetentionBatchReadsEnvironment(t *testing.T) {
	t.Setenv("MEMORY_AUDIT_EXPIRY_BATCH", "")
	if n, err := retentionBatch(); err != nil || n != memory.DefaultRetentionBatch {
		t.Fatal(n, err)
	}
	t.Setenv("MEMORY_AUDIT_EXPIRY_BATCH", "200000")
	if n, err := retentionBatch(); err != nil || n != 200000 {
		t.Fatal(n, err)
	}
	for _, raw := range []string{"0", "-1", "x", "500001"} {
		t.Setenv("MEMORY_AUDIT_EXPIRY_BATCH", raw)
		var usage daemonUsageError
		if _, err := retentionBatch(); !errors.As(err, &usage) || !strings.Contains(daemonFailureMessage(err), "MEMORY_AUDIT_EXPIRY_BATCH") {
			t.Fatal(raw, err)
		}
	}
}

// The timer for a server installed by hand starts a command this program takes, and the guide names every file
// that its owner has to write or copy.
func TestAuditRetentionUnitRunsAsTheGuideInstallsIt(t *testing.T) {
	read := func(path string) string {
		raw, err := os.ReadFile("../../" + path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	const name = "deploy/systemd/arkism-audit-retention"
	guide, ran := read("guide/server.md"), 0
	for line := range strings.Lines(read(name+".service") + read(name+".timer")) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "EnvironmentFile":
			if !strings.HasPrefix(value, "-") && !strings.Contains(guide, value) {
				t.Errorf("the guide does not say how to write %s", value)
			}
		case "ExecStart":
			ran++
			program, args, _ := strings.Cut(value, " ")
			if !strings.Contains(guide, program) {
				t.Errorf("the guide does not install %s", program)
			}
			addr, dials := fakeDatabase(t)
			_, code := runDaemon(t, map[string]string{"MEMORY_DATABASE_URL": "postgres://arkism_init@" + addr.String() + "/arkism?sslmode=disable&connect_timeout=2"}, strings.Fields(args)...)
			if code == 0 || dials.Load() == 0 {
				t.Errorf("%s did not reach the database: exit %d", value, code)
			}
		}
	}
	if ran != 1 || !strings.Contains(guide, name+".* /etc/systemd/system/") {
		t.Error("units:", ran, "or the guide does not copy them")
	}
}
