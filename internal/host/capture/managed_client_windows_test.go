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

func TestHookClientRefresh(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, ".config", "arkism")
	source := filepath.Join(root, "bundled.exe")
	if err := os.WriteFile(source, []byte("new client"), 0600); err != nil {
		t.Fatal(err)
	}
	// No hook client: hooks were never installed here, so nothing is written.
	if err := refreshHookClient(folder, source); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("hook client folder created", err)
	}
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(folder, instClient)
	if err := os.WriteFile(hook, []byte("old client"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(folder, "capture.json")
	if err := os.WriteFile(settings, []byte(`{"keep":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := refreshHookClient(folder, source); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(hook); err != nil || string(b) != "new client" {
		t.Fatal("hook client not refreshed", string(b), err)
	}
	if b, err := os.ReadFile(settings); err != nil || string(b) != `{"keep":true}` {
		t.Fatal("unrelated file changed", err)
	}
	// Already current: a second run leaves the image alone.
	if err := refreshHookClient(folder, source); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if name := e.Name(); name != instClient && name != "capture.json" && name != "refresh.lock" {
			t.Fatal("stray file left", name)
		}
	}
}

func TestHookClientRefreshWhileHookRuns(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, ".config", "arkism")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(folder, instClient)
	if err = os.WriteFile(hook, raw, 0700); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(hook, "-test.run=^TestManagedAgentSleeper$")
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
	source := filepath.Join(root, "bundled.exe")
	if err = os.WriteFile(source, []byte("new client"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = refreshHookClient(folder, source); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(hook); string(b) != "new client" {
		t.Fatal("hook client not replaced while a hook ran")
	}
	stdin.Close()
	if err = c.Wait(); err != nil {
		t.Fatal(err)
	}
	// The next refresh removes the image the finished hook ran from.
	if err = refreshHookClient(folder, source); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(folder)
	if len(entries) != 2 {
		t.Fatal("retired image left", entries)
	}
}
