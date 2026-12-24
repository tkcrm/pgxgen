package codegen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
)

// Check every schema against the complete set of producers, including later
// schemas and pending deletions. Multiple readers may share an input.
func (o *Orchestrator) protectInputs(ctx context.Context, plan *generationPlan, outputs *outputRegistry) error {
	plan.protected = newFileRegistry()
	protect := func(path, owner string, in *schemaInput) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		dest, err := outputpath.Resolve("", path)
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		// Callers supplying an in-memory configuration may have no file.
		if err != nil && (in != nil || !errors.Is(err, os.ErrNotExist)) {
			return err
		}
		if err := outputs.checkFile(dest, info, owner); err != nil {
			if in == nil || path == o.resolvePath(in.schema.SchemaDir) || !in.unchangedQuery(path, dest) {
				return err
			}
		}
		plan.protected.record(dest, info, owner)
		return nil
	}
	if err := protect(o.configPath, "config", nil); err != nil {
		return err
	}
	for _, in := range plan.inputs {
		owner := fmt.Sprintf("schema %q migration", in.schema.Name)
		for _, path := range in.files {
			if err := protect(path, owner, in); err != nil {
				return err
			}
		}
	}
	if len(plan.inputs) > 1 || len(plan.cleanup.enabled) > 0 {
		return o.checkQueryDirectories(ctx, plan)
	}
	return nil
}

// A migration scan would turn newly generated SQL into a protected input
// on the next run. Only the same schema can recognize its own unchanged
// queries, and cleanup adds ownership markers that prevent an exact match.
func (o *Orchestrator) checkQueryDirectories(ctx context.Context, plan *generationPlan) error {
	type migrationDir struct {
		input *schemaInput
		info  os.FileInfo
	}
	var dirs []migrationDir
	for _, in := range plan.inputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := os.Stat(o.resolvePath(in.schema.SchemaDir))
		if err != nil {
			return err
		}
		if info.IsDir() {
			dirs = append(dirs, migrationDir{in, info})
		}
	}
	for _, in := range plan.inputs {
		seen := make(map[string]bool)
		for _, q := range in.queries {
			if err := ctx.Err(); err != nil {
				return err
			}
			parent := filepath.Dir(q.dest)
			if seen[parent] {
				continue
			}
			seen[parent] = true
			info, err := os.Stat(parent)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			for _, dir := range dirs {
				if !os.SameFile(info, dir.info) {
					continue
				}
				reader := dir.input.schema
				cleanup := plan.cleanup.enabled[in.schema.Name] || plan.cleanup.enabled[reader.Name]
				if in == dir.input && !cleanup {
					continue
				}
				err := fmt.Errorf("schema %q SQL output %q is in schema %q schema_dir %q: use a separate queries_dir or custom query output_dir", in.schema.Name, q.path, reader.Name, reader.SchemaDir)
				if cleanup {
					return fmt.Errorf("auto_clean: %w", err)
				}
				return err
			}
		}
	}
	return nil
}

// A shared directory can contain this schema's own generated SQL. Allow
// only an exact repeat. Keep the path protected if rendering changes it.
func (in *schemaInput) unchangedQuery(path, dest string) bool {
	for _, q := range in.queries {
		if q.dest == dest && filepath.Base(path) == filepath.Base(q.path) {
			data, err := in.renderQuery(q, make(naming.Scope))
			if err != nil || len(data) == 0 {
				return false
			}
			current, err := os.ReadFile(dest)
			return err == nil && bytes.Equal(current, data)
		}
	}
	return false
}

// A symlink followed by ".." can name a different file after filepath.Join
// or filepath.Abs. Refuse ambiguous project roots and migration sources.
func checkInputPath(path string) error {
	clean := filepath.Clean(path)
	if path == clean {
		return nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	other, err := os.Stat(clean)
	if err != nil || !os.SameFile(info, other) {
		return fmt.Errorf("input %q changes identity when cleaned to %q", path, clean)
	}
	return nil
}

// Even when sqlc is not requested, other Go stages must not replace
// existing query inputs. The source of a planned query may not exist yet.
func (o *Orchestrator) checkPartialQueries(ctx context.Context, in *schemaInput, check func(string, os.FileInfo, string) error) error {
	sources, err := sqlcgen.QuerySources(o.configDir, in.schema)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, source := range sources {
		if seen[source] {
			continue
		}
		seen[source] = true
		if err := ctx.Err(); err != nil {
			return err
		}
		files, err := sqlcgen.QueryFiles("", source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, path := range files {
			dest, err := outputpath.Resolve("", path)
			if err != nil {
				return err
			}
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			if err := check(dest, info, "sqlc input"); err != nil {
				return err
			}
		}
	}
	return nil
}
