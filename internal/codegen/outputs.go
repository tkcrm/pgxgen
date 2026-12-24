package codegen

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
)

type existingOutput struct {
	path string
	info os.FileInfo
}

// The registry is scoped to one invocation. Files have one producer. A sqlc
// package also owns its directory because it emits a variable set of Go files.
type outputRegistry struct {
	fileRegistry
	cleanup      *cleanupPlan
	dirs         map[string]string
	packages     map[string]string
	models, sqlc map[string]string
}

type fileRegistry struct {
	existing map[int64][]existingOutput
	files    map[string]string
}

func newFileRegistry() fileRegistry {
	return fileRegistry{existing: make(map[int64][]existingOutput), files: make(map[string]string)}
}

func newOutputRegistry(cleanup *cleanupPlan) *outputRegistry {
	return &outputRegistry{
		cleanup:      cleanup,
		fileRegistry: newFileRegistry(),
		dirs:         make(map[string]string),
		packages:     make(map[string]string),
		models:       make(map[string]string),
		sqlc:         make(map[string]string),
	}
}

func outputConflict(path, prev, owner string) error {
	return fmt.Errorf("output %q conflicts between %s and %s", path, prev, owner)
}

// Reserve parent directories as well, so a late output cannot use another
// generator's file as a directory (or vice versa).
func (r *outputRegistry) directory(dir, owner string) error {
	for ; ; dir = filepath.Dir(dir) {
		if prev := r.files[dir]; prev != "" {
			return outputConflict(dir, prev, owner)
		}
		if r.dirs[dir] != "" {
			return nil
		}
		r.dirs[dir] = owner
		if filepath.Dir(dir) == dir {
			return nil
		}
	}
}

func (r *outputRegistry) file(path, owner string) (string, error) {
	dest, err := r.reserve(path, owner)
	if err != nil {
		return "", err
	}
	return dest, r.cleanup.checkOutputClaims(path, dest)
}

func (r *outputRegistry) reserve(path, owner string) (string, error) {
	dest, err := outputpath.Resolve("", path)
	if err != nil {
		return "", fmt.Errorf("resolve %s output %q: %w", owner, path, err)
	}
	if prev := r.dirs[dest]; prev != "" {
		return "", outputConflict(dest, prev, owner)
	}
	info, err := os.Stat(dest)
	if err == nil {
		if info.IsDir() {
			return "", fmt.Errorf("%s output %q is a directory", owner, dest)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect %s output %q: %w", owner, dest, err)
	}
	if err := r.checkFile(dest, info, owner); err != nil {
		return "", err
	}
	if err := r.directory(filepath.Dir(dest), owner); err != nil {
		return "", err
	}
	r.record(dest, info, owner)
	return dest, nil
}

func (r fileRegistry) record(dest string, info os.FileInfo, owner string) {
	r.files[dest] = owner
	if info != nil {
		size := info.Size()
		r.existing[size] = append(r.existing[size], existingOutput{path: dest, info: info})
	}
}

func (r fileRegistry) checkFile(dest string, info os.FileInfo, owner string) error {
	if prev := r.files[dest]; prev != "" {
		return outputConflict(dest, prev, owner)
	}
	if info != nil {
		return r.checkAlias(dest, info, owner)
	}
	return nil
}

// Hard links have distinct normalized paths. Compare only files of
// equal size to avoid scanning unrelated outputs on a repeated run.
func (r fileRegistry) checkAlias(dest string, info os.FileInfo, owner string) error {
	for _, previous := range r.existing[info.Size()] {
		if previous.path != dest && os.SameFile(info, previous.info) {
			return fmt.Errorf("output %q for %s is the same file as %q for %s", dest, owner, previous.path, r.files[previous.path])
		}
	}
	return nil
}

func (r *outputRegistry) queries(input *schemaInput, origin string, planned sqlcgen.QueryOverlay) error {
	for i := range input.queries {
		q := &input.queries[i]
		owner := fmt.Sprintf("crud table %q", q.table)
		if q.custom != nil {
			owner = fmt.Sprintf("custom query %q", q.custom.Name)
		}
		dest, err := r.file(q.path, origin+" "+owner)
		if err != nil {
			return err
		}
		q.dest = dest
		planned[dest] = sqlcgen.File{Path: q.path}
	}
	return nil
}

func (r *outputRegistry) sqlcPackages(in *schemaInput, configDir, owner string) error {
	packages := in.sqlc.Outputs(configDir)
	if len(packages) > 0 {
		work, err := outputpath.Resolve(configDir, ".pgxgen")
		if err != nil {
			return err
		}
		if info, err := os.Stat(work); err == nil && !info.IsDir() {
			return fmt.Errorf("%s config directory %q is not a directory", owner, work)
		}
		if err := r.directory(work, owner); err != nil {
			return err
		}
	}
	for _, pkg := range packages {
		if err := r.goPackage(pkg.Dir, owner, filepath.Base(pkg.Dir), true); err != nil {
			return err
		}
		for _, file := range pkg.Files {
			if _, err := r.file(filepath.Join(pkg.Dir, file), owner); err != nil {
				return err
			}
		}
	}
	return nil
}

// Query filenames depend on sqlc compilation. Reserve its entire *.sql.go
// namespace, including new destinations used as directories by a later schema.
// Existing files also participate in physical identity checks for linked paths.
func (r *outputRegistry) checkSQLCQueries() error {
	if len(r.sqlc) == 0 {
		return nil
	}
	for _, path := range slices.Sorted(maps.Keys(r.dirs)) {
		if owner := r.sqlc[filepath.Dir(path)]; owner != "" && strings.HasSuffix(path, ".sql.go") {
			return outputConflict(path, owner, r.dirs[path])
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(r.sqlc)) {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect %s outputs: %w", r.sqlc[dir], err)
		}
		seen := make(map[string]bool)
		for _, entry := range entries {
			// On a case-insensitive volume a mixed-case suffix can
			// name the very file sqlc will write. Probe its spelling.
			const suffix = ".sql.go"
			name := entry.Name()
			if len(name) < len(suffix) || !strings.EqualFold(name[len(name)-len(suffix):], suffix) {
				continue
			}
			path := filepath.Join(dir, name[:len(name)-len(suffix)]+suffix)
			if seen[path] {
				continue
			}
			if !strings.HasSuffix(name, suffix) {
				if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
					continue
				}
			}
			seen[path] = true
			// This namespace includes unrelated files. Check ownership
			// only for outputs selected by preview or compilation.
			if _, err := r.reserve(path, r.sqlc[dir]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *outputRegistry) goPackage(path, owner, name string, sqlc bool) error {
	dir, err := outputpath.Resolve("", path)
	if err != nil {
		return fmt.Errorf("resolve %s directory %q: %w", owner, path, err)
	}
	if err := r.directory(dir, owner); err != nil {
		return err
	}
	if prev := r.sqlc[dir]; prev != "" {
		return outputConflict(dir, prev, owner)
	}
	if prev := r.models[dir]; prev != "" && (sqlc || r.packages[dir] != name) {
		return outputConflict(dir, prev, owner)
	}
	if sqlc {
		r.sqlc[dir] = owner
	} else {
		r.models[dir] = owner
	}
	r.packages[dir] = name
	return nil
}
