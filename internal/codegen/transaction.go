package codegen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
)

type replacement struct {
	result        GenerationResult
	dest          string
	work          *workspace
	before, after outputpath.TemporaryFile
}

type transaction struct {
	changes []replacement
	scratch map[string]*workspace
	created []outputpath.Directory
}

// Prepare all bytes and backups before changing any destination. The
// scratch directories sit on the destination filesystem so each rename
// is local, even if different packages live on different volumes.
func applyResults(ctx context.Context, results []GenerationResult, rename func(string, string) error) (err error) {
	tx := transaction{scratch: make(map[string]*workspace)}
	defer func() { err = errors.Join(err, tx.cleanup(err != nil)) }()
	for _, result := range results {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := tx.prepare(result); err != nil {
			return fmt.Errorf("prepare %q: %w", result.Path, err)
		}
	}
	for i, change := range tx.changes {
		if err := change.publish(ctx, rename); err != nil {
			return errors.Join(fmt.Errorf("publish %q: %w", change.dest, err), tx.rollback(i))
		}
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, tx.rollback(len(tx.changes)))
	}
	return nil
}

// Never replace a destination that appeared or changed after rendering.
// The action, rather than the length of Existing, distinguishes an empty
// file from an absent one.
func (r replacement) checkPath() error {
	dest, err := outputpath.Resolve("", r.result.Path)
	if err != nil {
		return err
	}
	if dest != r.dest {
		return fmt.Errorf("output target changed to %q", dest)
	}
	if r.work != nil {
		return r.work.check()
	}
	return nil
}

func (r replacement) check() error {
	if err := r.checkPath(); err != nil {
		return err
	}
	if r.result.Action != ActionCreate {
		return checkFile(r.dest, r.result.original, r.result.Existing)
	}
	_, err := os.Lstat(r.dest)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("output already exists")
}

func checkFile(dest string, original os.FileInfo, expected []byte) error {
	info, err := os.Lstat(dest)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || original != nil && (!os.SameFile(info, original) || info.Mode() != original.Mode()) {
		return fmt.Errorf("output %q changed during generation", dest)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, expected) {
		return errors.New("output changed during generation")
	}
	return nil
}

func (tx *transaction) prepare(result GenerationResult) error {
	if result.readErr != nil {
		return result.readErr
	}
	dest := result.dest
	if dest == "" {
		resolved, err := outputpath.Resolve("", result.Path)
		if err != nil {
			return err
		}
		dest = resolved
	}
	r := replacement{result: result, dest: dest}
	if err := r.check(); err != nil {
		return err
	}
	if result.Action == ActionUnchanged {
		return nil
	}
	work, err := tx.workspace(filepath.Dir(dest))
	if err != nil {
		return err
	}
	r.work = work
	mode := os.FileMode(0o644)
	if result.Action != ActionCreate {
		info, err := os.Stat(dest)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
		if mode&0o222 == 0 {
			return os.ErrPermission
		}
		r.before, err = work.write("before", filepath.Base(dest), result.Existing, mode, true)
		if err != nil {
			return err
		}
	}
	if result.Action != ActionDelete {
		r.after, err = work.write("after", filepath.Base(dest), result.Content, mode, result.Action != ActionCreate)
		if err != nil {
			return err
		}
	}
	tx.changes = append(tx.changes, r)
	return nil
}

func (r replacement) publish(ctx context.Context, rename func(string, string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.check(); err != nil {
		return err
	}
	if r.after.Path == "" {
		return os.Remove(r.dest)
	}
	if err := checkFile(r.after.Path, r.after.Info, r.result.Content); err != nil {
		return err
	}
	return rename(r.after.Path, r.dest)
}

func (tx *transaction) rollback(count int) error {
	var result error
	for _, r := range slices.Backward(tx.changes[:count]) {
		if err := r.restore(); err != nil {
			dir := filepath.Dir(r.dest)
			result = errors.Join(result, fmt.Errorf("rollback %q failed, inspect %q: %w", r.dest, r.work.root.Path, err))
			// Retain the backup for manual recovery.
			delete(tx.scratch, dir)
		}
	}
	return result
}

func (r replacement) restore() error {
	// Verify the parent even for deletions, where no file remains to check.
	if err := r.checkPath(); err != nil {
		return err
	}
	if r.after.Path == "" {
		if _, err := os.Lstat(r.dest); !errors.Is(err, os.ErrNotExist) {
			return errors.New("deleted output was recreated")
		}
	} else if err := checkFile(r.dest, r.after.Info, r.result.Content); err != nil {
		return err
	}
	if r.before.Path == "" {
		return os.Remove(r.dest)
	}
	if err := checkFile(r.before.Path, r.before.Info, r.result.Existing); err != nil {
		return err
	}
	return os.Rename(r.before.Path, r.dest)
}
