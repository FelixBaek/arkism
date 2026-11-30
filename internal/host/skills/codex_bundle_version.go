package skills

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var pluginPathPart = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,126}$`)
var pluginCacheVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][a-zA-Z0-9.-]+)?$`)

// The app-server's installed list selects a catalog for its client. Display the
// version of the local package separately when its sole manifest disagrees.
func codexBundleVersion(home, id string) string {
	name, market, ok := strings.Cut(id, "@")
	if !ok || !pluginPathPart.MatchString(name) || !pluginPathPart.MatchString(market) {
		return ""
	}
	cache, err := os.OpenRoot(filepath.Join(home, "plugins", "cache"))
	if err != nil {
		return ""
	}
	defer cache.Close()
	dir := filepath.Join(market, name)
	listing, err := cache.Open(dir)
	if err != nil {
		return ""
	}
	defer listing.Close()
	children, err := listing.ReadDir(64)
	if err != nil && err != io.EOF || len(children) >= 64 {
		return ""
	}
	version := ""
	for _, child := range children {
		if strings.HasPrefix(child.Name(), ".") || child.Type().IsRegular() {
			continue
		}
		if !child.IsDir() || version != "" || !pluginCacheVersion.MatchString(child.Name()) || len(child.Name()) > 40 {
			return ""
		}
		version = child.Name()
	}
	if version == "" {
		return ""
	}
	return manifestPluginVersion(cache, dir, name, version)
}
func manifestPluginVersion(cache *os.Root, dir, name, version string) string {
	file, err := cache.Open(filepath.Join(dir, version, ".codex-plugin", "plugin.json"))
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64*1024 {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, 64*1024+1))
	var manifest struct {
		Name    string
		Version string
	}
	if err != nil || len(data) > 64*1024 || json.Unmarshal(data, &manifest) != nil || manifest.Name != name || manifest.Version != version {
		return ""
	}
	return version
}
