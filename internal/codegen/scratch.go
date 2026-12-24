package codegen

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
)

// A workspace belongs to a single destination directory. Record the
// files we create individually, so cleanup leaves unrelated entries alone.
type workspace struct {
	parent, root outputpath.Directory
	dirs         []outputpath.Directory
	files        []outputpath.TemporaryFile
}

func (tx *transaction) workspace(dir string) (*workspace, error) {
	if w := tx.scratch[dir]; w != nil {
		err := w.check()
		return w, err
	}
	if err := tx.mkdir(dir); err != nil {
		return nil, err
	}
	parent, err := outputpath.RecordDirectory(dir)
	if err != nil {
		return nil, err
	}
	path, err := os.MkdirTemp(dir, ".pgxgen-write-")
	if err != nil {
		return nil, err
	}
	root, err := outputpath.RecordDirectory(path)
	if err != nil {
		return nil, err
	}
	w := &workspace{parent: parent, root: root}
	tx.scratch[dir] = w
	for _, part := range []string{"before", "after"} {
		path := filepath.Join(root.Path, part)
		if err := os.Mkdir(path, 0o700); err != nil {
			return nil, err
		}
		child, err := outputpath.RecordDirectory(path)
		if err != nil {
			return nil, err
		}
		w.dirs = append(w.dirs, child)
	}
	return w, nil
}

func (w *workspace) check() error {
	if err := w.parent.Check(); err != nil {
		return err
	}
	if err := w.root.Check(); err != nil {
		return err
	}
	for _, dir := range w.dirs {
		if err := dir.Check(); err != nil {
			return err
		}
	}
	return nil
}

func (w *workspace) write(part, base string, data []byte, mode os.FileMode, preserve bool) (outputpath.TemporaryFile, error) {
	path := filepath.Join(w.root.Path, part, base)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return outputpath.TemporaryFile{}, err
	}
	_, err = f.Write(data)
	if err == nil && preserve {
		err = f.Chmod(mode)
	}
	info, statErr := f.Stat()
	file := outputpath.TemporaryFile{Path: path, Info: info}
	if statErr == nil {
		w.files = append(w.files, file)
	}
	return file, errors.Join(err, statErr, f.Close())
}

func (w *workspace) cleanup() error {
	if err := w.check(); err != nil {
		return err
	}
	for _, f := range w.files {
		if err := f.Remove(); err != nil {
			return err
		}
	}
	for _, dir := range w.dirs {
		if err := os.Remove(dir.Path); err != nil {
			return err
		}
	}
	return os.Remove(w.root.Path)
}

// Record exactly the directories this invocation created.
func (tx *transaction) mkdir(dir string) error {
	if err := os.Mkdir(dir, 0o755); errors.Is(err, os.ErrNotExist) && filepath.Dir(dir) != dir {
		if err := tx.mkdir(filepath.Dir(dir)); err != nil {
			return err
		}
		return tx.mkdir(dir)
	} else if errors.Is(err, os.ErrExist) {
		return nil
	} else if err != nil {
		return err
	}
	created, err := outputpath.RecordDirectory(dir)
	if err != nil {
		return err
	}
	tx.created = append(tx.created, created)
	return nil
}

func (tx *transaction) cleanup(failed bool) error {
	var result error
	for _, w := range tx.scratch {
		result = errors.Join(result, w.cleanup())
	}
	if failed {
		for _, dir := range slices.Backward(tx.created) {
			// An unrelated entry may have appeared. Remove only empty owned directories.
			if dir.Check() == nil {
				_ = os.Remove(dir.Path)
			}
		}
	}
	return result
}
