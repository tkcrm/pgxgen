package outputpath

import (
	"errors"
	"fmt"
	"os"
)

// Directory records the identity of a directory used during one generation.
// The path may refer to an unrelated replacement by cleanup time.
type Directory struct {
	Path string
	info os.FileInfo
}

func RecordDirectory(path string) (Directory, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Directory{}, err
	}
	if !info.IsDir() {
		return Directory{}, fmt.Errorf("expected directory %q", path)
	}
	return Directory{path, info}, nil
}

func (d Directory) Check() error {
	current, err := os.Lstat(d.Path)
	if err != nil {
		return err
	}
	if !current.IsDir() || !os.SameFile(d.info, current) {
		return fmt.Errorf("directory %q was replaced", d.Path)
	}
	return nil
}

// TemporaryFile retains the identity obtained from the open descriptor
// before the file is closed or renamed.
type TemporaryFile struct {
	Path string
	Info os.FileInfo
}

func (f TemporaryFile) Remove() error {
	info, err := os.Lstat(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !os.SameFile(info, f.Info) {
		return fmt.Errorf("temporary file %q was replaced", f.Path)
	}
	return os.Remove(f.Path)
}
