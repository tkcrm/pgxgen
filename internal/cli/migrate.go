package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/tkcrm/pgxgen/internal/config"
)

func migrateInPlace(path, sqlcPath string, replace func(string, string) error) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect original config: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("in-place migration requires a regular file: %s", path)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read original config: %w", err)
	}
	converted, err := config.ConvertV1ToV2(original, path, sqlcPath)
	if err != nil {
		return err
	}

	// Reserve the backup exclusively, even if another migration starts now.
	// Once complete it remains available if staging or replacement fails.
	backupPath := path + ".v1.bak"
	backup, err := os.OpenFile(backupPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create v1 backup: %w", err)
	}
	if err := writeMigrationFile(backup, original); err != nil {
		return fmt.Errorf("write v1 backup: %w", errors.Join(err, os.Remove(backupPath)))
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".pgxgen-migrate-*")
	if err != nil {
		return fmt.Errorf("stage v2 config: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("preserve config permissions: %w", err)
	}
	if err := writeMigrationFile(tmp, converted); err != nil {
		return fmt.Errorf("write staged v2 config: %w", err)
	}
	if err := replace(tmp.Name(), path); err != nil {
		return fmt.Errorf("replace config %s (backup retained at %s): %w", path, backupPath, err)
	}
	return nil
}

func writeMigrationFile(f *os.File, data []byte) error {
	_, err := f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func writeMigrationOutput(w io.Writer, data []byte) error {
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
