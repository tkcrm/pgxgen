package ver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Keep the staging directory beside the executable for a same-filesystem rename.
// Record only files we exclusively created, even on a partial write.
type updateStage struct {
	dir   string
	info  os.FileInfo
	files []os.FileInfo
}

func newUpdateStage(parent string) (*updateStage, error) {
	dir, err := os.MkdirTemp(parent, ".pgxgen-update-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create update directory in %s: %w", parent, err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("update directory %q was replaced", dir)
	}
	return &updateStage{dir: dir, info: info}, nil
}

func (s *updateStage) checkDir() error {
	current, err := os.Lstat(s.dir)
	if err != nil {
		return err
	}
	if !current.IsDir() || !os.SameFile(s.info, current) {
		return fmt.Errorf("update directory %q was replaced", s.dir)
	}
	return nil
}

func stagedFileInfo(path string, original os.FileInfo) (os.FileInfo, error) {
	current, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !current.Mode().IsRegular() || !os.SameFile(original, current) ||
		original.Mode() != current.Mode() || original.Size() != current.Size() {
		return nil, fmt.Errorf("update file %q was replaced", path)
	}
	return current, nil
}

func sameStagedFile(path string, info os.FileInfo) bool {
	current, err := stagedFileInfo(path, info)
	return err == nil && info.ModTime().Equal(current.ModTime())
}

func (s *updateStage) check() error {
	if err := s.checkDir(); err != nil {
		return err
	}
	for _, info := range s.files {
		path := filepath.Join(s.dir, info.Name())
		if !sameStagedFile(path, info) {
			return fmt.Errorf("update file %q was replaced", path)
		}
	}
	return nil
}

func (s *updateStage) writeFile(name string, write func(*os.File) error) error {
	if err := s.checkDir(); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, name), os.O_CREATE|os.O_RDWR|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	writeErr := write(f)
	opened, err := f.Stat()
	closeErr := f.Close()
	// Windows can finalize the modification time on Close. Capture it
	// only after verifying the path still names the file we created.
	if err == nil {
		var closed os.FileInfo
		closed, err = stagedFileInfo(f.Name(), opened)
		if err == nil {
			s.files = append(s.files, closed)
		}
	}
	// A delayed write error on Close must prevent installation, too.
	return errors.Join(writeErr, err, closeErr)
}

func (s *updateStage) cleanup() {
	for _, info := range s.files {
		if s.checkDir() != nil {
			return
		}
		path := filepath.Join(s.dir, info.Name())
		if sameStagedFile(path, info) {
			_ = os.Remove(path)
		}
	}
	if s.checkDir() == nil {
		// Leave unexpected files and their containing directory in place.
		_ = os.Remove(s.dir)
	}
}
