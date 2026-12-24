package codegen

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/constants"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
)

type existingOutput struct {
	path string
	info os.FileInfo
}

// The registry is scoped to one invocation. Files have one producer. A sqlc
// package also owns its directory because it emits a variable set of Go files.
type outputRegistry struct {
	existing     map[int64][]existingOutput
	queryDirs    map[string]naming.Scope
	files, dirs  map[string]string
	packages     map[string]string
	models, sqlc map[string]string
}

func newOutputRegistry() *outputRegistry {
	return &outputRegistry{
		existing:  make(map[int64][]existingOutput),
		queryDirs: make(map[string]naming.Scope),
		files:     make(map[string]string),
		dirs:      make(map[string]string),
		packages:  make(map[string]string),
		models:    make(map[string]string),
		sqlc:      make(map[string]string),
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
	dest, err := outputpath.Resolve("", path)
	if err != nil {
		return "", fmt.Errorf("resolve %s output %q: %w", owner, path, err)
	}
	if prev := r.files[dest]; prev != "" {
		return "", outputConflict(dest, prev, owner)
	}
	if prev := r.dirs[dest]; prev != "" {
		return "", outputConflict(dest, prev, owner)
	}
	if info, err := os.Stat(dest); err == nil {
		if info.IsDir() {
			return "", fmt.Errorf("%s output %q is a directory", owner, dest)
		}
		if err := r.checkAlias(dest, info, owner); err != nil {
			return "", err
		}
		size := info.Size()
		r.existing[size] = append(r.existing[size], existingOutput{path: dest, info: info})
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect %s output %q: %w", owner, dest, err)
	}
	if err := r.directory(filepath.Dir(dest), owner); err != nil {
		return "", err
	}
	r.files[dest] = owner
	return dest, nil
}

// Hard links have distinct normalized paths. Compare only files of
// equal size to avoid scanning unrelated outputs on a repeated run.
func (r *outputRegistry) checkAlias(dest string, info os.FileInfo, owner string) error {
	for _, previous := range r.existing[info.Size()] {
		if previous.path != dest && os.SameFile(info, previous.info) {
			return fmt.Errorf("output %q for %s is the same file as %q for %s", dest, owner, previous.path, r.files[previous.path])
		}
	}
	return nil
}

func (r *outputRegistry) queries(input *schemaInput, origin string, planned map[string]bool) error {
	input.queryScopes = make(map[string]naming.Scope)
	add := func(path, owner string) error {
		dest, err := r.file(path, origin+" "+owner)
		if err != nil {
			return err
		}
		dir := filepath.Dir(dest)
		planned[dest], planned[dir] = true, true
		if r.queryDirs[dir] == nil {
			r.queryDirs[dir] = make(naming.Scope)
		}
		input.queryScopes[path] = r.queryDirs[dir]
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(input.crudPaths)) {
		if err := add(input.crudPaths[key], fmt.Sprintf("crud table %q", key)); err != nil {
			return err
		}
	}
	for i, path := range input.customPaths {
		if err := add(path, fmt.Sprintf("custom query %q", input.schema.CustomQueries[i].Name)); err != nil {
			return err
		}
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
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".sql.go") {
				if _, err := r.file(filepath.Join(dir, entry.Name()), r.sqlc[dir]); err != nil {
					return err
				}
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

type generationPlan struct {
	inputs    []*schemaInput
	constants []constants.File
	cleanup   *cleanupPlan
}
