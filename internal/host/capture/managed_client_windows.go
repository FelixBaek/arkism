//go:build windows

package capture

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
	"golang.org/x/sys/windows"
)

// Managed desktops keep their existing scopes and hook settings. The enrolled stdio client
// and the hook client those settings name are refreshed.
// A running Windows image can be renamed and finish its session.
const managedImage = "arkism.exe"
const managedReceipt = "current.sha256"

func regularManagedFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attr, err := windows.GetFileAttributes(p)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false, errors.New("unexpected managed client file")
	}
	return true, nil
}

func managedDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func lockManagedClient(dir string) (func(), error) {
	path := filepath.Join(dir, "refresh.lock")
	if _, err := regularManagedFile(path); err != nil {
		return nil, err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return func() { windows.CloseHandle(h) }, nil
}

func refreshManagedClient(dir, source string, enroll bool) error {
	marker := filepath.Join(dir, managedReceipt)
	hasReceipt, err := regularManagedFile(marker)
	if err != nil {
		return err
	}
	if !hasReceipt && !enroll {
		return nil
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(canonical), filepath.Clean(dir)) {
		return errors.New("unexpected managed client directory")
	}
	unlock, err := lockManagedClient(dir)
	if err != nil {
		return err
	}
	defer unlock()
	return updateManagedImage(dir, source, enroll)
}

func updateManagedImage(dir, source string, enroll bool) error {
	marker := filepath.Join(dir, managedReceipt)
	current := filepath.Join(dir, managedImage)
	registered, err := regularManagedFile(marker)
	if err != nil {
		return err
	}
	if !registered && !enroll {
		return nil
	}
	exists, err := regularManagedFile(current)
	if err != nil {
		return err
	}
	expected, err := managedDigest(source)
	if err != nil {
		return err
	}
	prior, err := managedPriorDigest(marker, registered)
	if err != nil {
		return err
	}
	var actual string
	if exists {
		actual, err = managedDigest(current)
		if err != nil {
			return err
		}
		if actual != expected && actual != prior {
			return errors.New("managed client changed outside Arkism")
		}
	}
	if actual != expected {
		if err = publishManagedImage(dir, source, expected, actual); err != nil {
			return err
		}
	}
	if prior != expected {
		if err = host.AtomicWrite(marker, expected+"\n"); err != nil {
			return err
		}
	}
	cleanRetiredManagedClients(dir)
	return nil
}

func managedPriorDigest(marker string, registered bool) (string, error) {
	if !registered {
		return "", nil
	}
	info, err := os.Lstat(marker)
	if err != nil {
		return "", err
	}
	if info.Size() > 128 {
		return "", errors.New("invalid managed client receipt")
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(data))
	h, err := hex.DecodeString(s)
	if err != nil || len(h) != sha256.Size {
		return "", errors.New("invalid managed client receipt")
	}
	return s, nil
}

func cleanRetiredManagedClients(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		parts := strings.Split(entry.Name(), "-")
		if len(parts) != 3 || parts[0] != "retired" || len(parts[1]) != 64 || !strings.HasSuffix(parts[2], ".exe") {
			continue
		}
		if _, err := strconv.ParseUint(strings.TrimSuffix(parts[2], ".exe"), 10, 64); err != nil {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if ok, _ := regularManagedFile(path); !ok {
			continue
		}
		if digest, err := managedDigest(path); err == nil && digest == parts[1] {
			_ = os.Remove(path)
		}
	}
}

func publishManagedImage(dir, source, expected, prior string) error {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	f, err := os.CreateTemp(dir, "stage-*.tmp")
	if err != nil {
		return err
	}
	stage := f.Name()
	defer os.Remove(stage)
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, hash), src)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if hex.EncodeToString(hash.Sum(nil)) != expected {
		return errors.New("bundled client changed during refresh")
	}
	current := filepath.Join(dir, managedImage)
	if err = os.Rename(stage, current); err == nil || prior == "" {
		return err
	}
	// The image is in use. Move only our validated file, then publish the new
	// image. The enrollment receipt permits recovery after an interrupted swap.
	aside := filepath.Join(dir, "retired-"+prior+"-"+strings.TrimSuffix(strings.TrimPrefix(filepath.Base(stage), "stage-"), ".tmp")+".exe")
	if _, err := os.Lstat(aside); !errors.Is(err, os.ErrNotExist) {
		return errors.New("retired file already exists")
	}
	if err = os.Rename(current, aside); err != nil {
		return err
	}
	if err = os.Rename(stage, current); err != nil {
		return errors.Join(err, os.Rename(aside, current))
	}
	return nil
}

// refreshHookClient brings the agents' hook client (folder/arkism.exe, the copy install-arkism
// wrote and every hook command names) up to source. A managed desktop never reruns
// install-arkism, so without this its hooks kept the client of the first install while the MCP
// client moved on. Hook settings are left as they are; a missing client means hooks were never
// installed here and nothing is written. A hook running from the old image keeps it: the image is
// moved aside, as for the managed client, and removed on a later refresh.
func refreshHookClient(folder, source string) error {
	current := filepath.Join(folder, instClient)
	exists, err := regularManagedFile(current)
	if err != nil || !exists {
		return err
	}
	unlock, err := lockManagedClient(folder)
	if err != nil {
		return err
	}
	defer unlock()
	expected, err := managedDigest(source)
	if err != nil {
		return err
	}
	actual, err := managedDigest(current)
	if err != nil {
		return err
	}
	if actual != expected {
		if err = publishManagedImage(folder, source, expected, actual); err != nil {
			return err
		}
	}
	cleanRetiredManagedClients(folder)
	return nil
}

func managedClientMain(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	enroll := len(args) == 1 && args[0] == "--enroll"
	if len(args) != 0 && !enroll {
		return 2
	}
	local := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(local) {
		return 1
	}
	dir := filepath.Join(local, "dev.arkism.desktop", "managed-agent-client")
	if err := refreshManagedClient(dir, host.Executable(), enroll); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_, err := os.Lstat(filepath.Join(dir, managedReceipt))
	if err == nil {
		if err := refreshHookClient(filepath.Join(host.Home, ".config", "arkism"), host.Executable()); err != nil {
			fmt.Fprintln(stderr, "hook client:", err)
			return 1
		}
	}
	if err := json.NewEncoder(stdout).Encode(map[string]any{"enrolled": err == nil, "client": filepath.Join(dir, managedImage)}); err != nil {
		return 1
	}
	return 0
}

func init() { host.Register("refresh-managed-agent-client", managedClientMain) }
