package host

import (
	"os"
	"path/filepath"
)

// linkTarget is the file path stands for: a symbolic link's target, also when that does not exist yet.
func linkTarget(path string) string {
	for range 40 { // the kernel's own limit on a chain of links
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			return resolved
		}
		link, err := os.Readlink(path)
		if err != nil {
			break
		}
		if !filepath.IsAbs(link) {
			// A relative link starts at the folder that really holds it.
			dir, err := filepath.EvalSymlinks(filepath.Dir(path))
			if err != nil {
				break
			}
			link = filepath.Join(dir, link)
		}
		path = link
	}
	return path
}

// StagedFile is new content for a settings file, written beside it but not in its place yet.
type StagedFile struct {
	Path string // the file itself, where the settings path is a link to it
	tmp  string
}

// StageFile writes data beside the file that path stands for: a symbolic link stays and its target is
// replaced, an existing file keeps its permission bits, and a new one is private to this user. It
// fails where the file could not be replaced.
func StageFile(path string, data []byte) (*StagedFile, error) {
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	return stageFile(path, data, mode)
}

// stageFile is StageFile with the permission bits given; the new content never has wider ones.
func stageFile(path string, data []byte, mode os.FileMode) (*StagedFile, error) {
	path = linkTarget(path)
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".arkism-*")
	if err != nil {
		return nil, err
	}
	staged := &StagedFile{path, f.Name()}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(staged.tmp, mode)
	}
	if err != nil {
		staged.Discard()
		return nil, err
	}
	return staged, nil
}

// Commit puts the content in place; after an error it can be tried again or discarded.
func (f *StagedFile) Commit() error { return os.Rename(f.tmp, f.Path) }

// Discard drops the content; after Commit it does nothing.
func (f *StagedFile) Discard() { os.Remove(f.tmp) }

// ReplaceFile replaces a settings file another program owns, as StageFile describes.
func ReplaceFile(path string, data []byte) error {
	return commitStaged(StageFile(path, data))
}

// ReplacePrivateFile is ReplaceFile for content with a key in it: only this user can read the file from
// then on, whatever it allowed before.
func ReplacePrivateFile(path string, data []byte) error {
	return commitStaged(stageFile(path, data, 0o600))
}

func commitStaged(f *StagedFile, err error) error {
	if err != nil {
		return err
	}
	defer f.Discard()
	return f.Commit()
}
