package capture

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDetachedDrainLockDirectory(t *testing.T) {
	state := t.TempDir()
	lock := filepath.Join(state, "drain.lock")
	if detachedDrainCommand(state) == nil {
		t.Fatal("initial drain suppressed")
	}
	if err := os.Mkdir(lock, 0700); err != nil {
		t.Fatal(err)
	}
	if detachedDrainCommand(state) != nil {
		t.Fatal("would launch a child unable to take the lock")
	}
	original := capState
	capState = state
	defer func() { capState = original }()
	spawnDrain()
	log, err := os.ReadFile(filepath.Join(state, "metrics.jsonl"))
	if err != nil || !bytes.Contains(log, []byte("invalid_lock_directory")) {
		t.Fatal("missing hook error", err)
	}
	if err := drain(false); err == nil {
		t.Fatal("explicit drain did not report the invalid lock")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if detachedDrainCommand(state) == nil {
		t.Fatal("ordinary file must allow the child to attempt the lock")
	}
}
