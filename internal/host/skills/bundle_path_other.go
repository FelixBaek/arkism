//go:build !windows && !unix

package skills

import "path/filepath"

func bundlePath(name string) (string, error) { return filepath.Abs(name) }
