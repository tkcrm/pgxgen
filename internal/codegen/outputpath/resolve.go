// Package outputpath identifies generation targets before they are created.
package outputpath

import (
	"errors"
	"os"
	"path/filepath"
)

// Resolve returns a comparison key for a path relative to dir. Resolve links in
// the existing prefix while preserving any not-yet-created suffix. Lstat keeps
// a dangling symlink distinct from a missing path so EvalSymlinks can reject it.
func Resolve(dir, path string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var suffix string
	for {
		_, err := os.Lstat(path)
		if err == nil {
			base, err := filepath.EvalSymlinks(path)
			if err != nil {
				return "", err
			}
			return filepath.Join(base, suffix), nil
		}
		parent := filepath.Dir(path)
		if !errors.Is(err, os.ErrNotExist) || parent == path {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(path), suffix)
		path = parent
	}
}
