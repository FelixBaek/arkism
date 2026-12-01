//go:build windows

package capture

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestManagedAgentSleeper(t *testing.T) {
	if os.Getenv("ARKISM_TEST_MANAGED_CLIENT_CHILD") != "1" {
		return
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestManagedAgentRefreshSession(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "managed-agent-client")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = refreshManagedClient(dir, self, false); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unenrolled directory created")
	}
	if err = refreshManagedClient(dir, self, true); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(dir, managedImage)
	c := exec.Command(current, "-test.run=^TestManagedAgentSleeper$")
	c.Env = append(os.Environ(), "ARKISM_TEST_MANAGED_CLIENT_CHILD=1")
	stdin, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stdin.Close()
		if c.ProcessState == nil {
			c.Wait()
		}
	}()
	update := filepath.Join(root, "candidate.exe")
	if err = os.WriteFile(update, []byte("updated synthetic image"), 0600); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, "retired-unrelated.exe")
	if err = os.WriteFile(foreign, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = refreshManagedClient(dir, update, false); err != nil {
		t.Fatal(err)
	}
	if _, err = stdin.Write([]byte("session remains open")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(current); err != nil || string(b) != "updated synthetic image" {
		t.Fatal("new image missing", err)
	}
	stdin.Close()
	if err = c.Wait(); err != nil {
		t.Fatal(err)
	}
	if err = refreshManagedClient(dir, update, false); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 4 {
		t.Fatal("unexpected retired files", entries, err)
	}
	if err = os.WriteFile(current, []byte("user change"), 0600); err != nil {
		t.Fatal(err)
	}
	if refreshManagedClient(dir, self, false) == nil {
		t.Fatal("unexpected image overwritten")
	}
	if b, _ := os.ReadFile(current); string(b) != "user change" {
		t.Fatal("user change lost")
	}
}
