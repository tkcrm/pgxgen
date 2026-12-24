package codegen

import (
	"bytes"
	"context"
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

type cleanupPlan struct {
	configDir, configName string
	opts                  GenerateOpts
	root                  string
	file                  GenerationResult
	history               manifest
	enabled               map[string]bool
	claims                map[string]*outputClaims
	foreign               bool
	pending               map[string]GenerationResult
}

func (c *cleanupPlan) managesOutputs() bool {
	return len(c.enabled) != 0 || c.file.original != nil
}

// A render may retire outputs or discover new claims. Keep the original
// manifest, pending comparisons and lookup cache intact for another render.
func (c *cleanupPlan) forRender() *cleanupPlan {
	next := *c
	next.history.Outputs = maps.Clone(c.history.Outputs)
	next.pending = maps.Clone(c.pending)
	next.claims = maps.Clone(c.claims)
	return &next
}

func (c *cleanupPlan) owns(schemas []string) bool {
	for _, s := range schemas {
		if !c.enabled[s] {
			return false
		}
	}
	return true
}

func (c *cleanupPlan) relative(path string) (string, error) {
	root, err := filepath.Abs(c.configDir)
	if err != nil {
		return "", err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, path)
	return filepath.ToSlash(rel), err
}

func (c *cleanupPlan) check(path, dest string, owner artifact) error {
	if !owner.validName(path) || dest != filepath.Join(c.root, filepath.FromSlash(path)) {
		return fmt.Errorf("unsafe auto_clean output %q: expected a generated file under the config directory without symlinks", path)
	}
	return c.checkClaims(dest)
}

// Inspect selected records before staging any query. Unselected records
// remain in the next manifest with their previous digests.
func (c *cleanupPlan) plan(ctx context.Context, inputs []*schemaInput, registry *outputRegistry, planned, removed sqlcgen.QueryOverlay, stale map[string]bool) error {
	seen := map[string]bool{}
	for _, in := range inputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := in.schema.Name
		if seen[name] {
			return fmt.Errorf("duplicate schema name %q", name)
		}
		seen[name] = true
	}
	if len(c.enabled) > 0 {
		if _, err := registry.file(c.file.Path, "auto_clean manifest"); err != nil {
			return err
		}
	}
	for _, path := range slices.Sorted(maps.Keys(c.history.Outputs)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := c.history.Outputs[path]
		selected := c.opts.includes(item.Stage) && c.owns(item.Schemas)
		full := filepath.Join(c.configDir, filepath.FromSlash(path))
		if item.Retired {
			// A retired record can justify an empty source, never a claim on
			// the path or on a file created there by a different owner.
			if selected {
				removed[filepath.Join(c.root, filepath.FromSlash(path))] = sqlcgen.File{Path: full}
			}
			continue
		}
		dest, err := outputpath.Resolve("", full)
		if err != nil {
			return err
		}
		if err := c.check(path, dest, item); err != nil {
			return err
		}
		// Reserve every live record, including disabled schemas and targets
		// outside this run. Only selected records can become deletions.
		if registry.files[dest] == "" {
			if _, err := registry.file(full, "prior "+item.Stage+" output"); err != nil {
				return err
			}
		}
		if !selected {
			continue
		}
		if item.Stage == "crud" {
			if _, active := planned[dest]; !active {
				removed[dest] = sqlcgen.File{Path: full}
				stale[dest] = true
			}
		}
		r := PrepareResult(full, nil)
		if r.readErr != nil {
			return r.readErr
		}
		// Check reports user edits as drift. Keep every path and ownership
		// check in force, including for obsolete files.
		if r.original != nil {
			if r.dest != dest {
				return fmt.Errorf("auto_clean output path %q changed during generation", path)
			}
			if !c.opts.checking && (item.SHA256 != digest(r.Existing) || !item.generated(path, r.Existing)) {
				return fmt.Errorf("refusing to change modified or unrecognized output %q", path)
			}
		}
		c.pending[path] = r
	}
	return c.checkQueryAliases(ctx, inputs, stale)
}

func (c *cleanupPlan) preview(ctx context.Context, in *schemaInput, queries sqlcgen.QueryOverlay) error {
	if !c.managesOutputs() && !c.foreign {
		return nil
	}
	files, err := in.sqlc.PreviewOutputs(ctx, c.configDir, queries)
	if err != nil {
		return err
	}
	for _, output := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := PrepareResult(output, nil)
		if err := c.track("sqlc", []string{in.schema.Name}, &r); err != nil {
			return err
		}
	}
	return nil
}

func (c *cleanupPlan) track(stage string, schemas []string, r *GenerationResult) error {
	if r.readErr != nil {
		return r.readErr
	}
	// Keep the marker when disabling cleanup on an unchanged project.
	if stage == "crud" && bytes.HasSuffix(r.Existing, []byte(queryFooter)) && bytes.Equal(bytes.TrimSuffix(r.Existing, []byte(queryFooter)), r.Content) {
		r.Content = r.Existing
		r.Action = ActionUnchanged
	}
	if !c.managesOutputs() {
		return c.checkOutputClaims(r.Path, r.dest)
	}
	path, err := c.relative(r.Path)
	if err != nil {
		return err
	}
	item := artifact{Stage: stage, Schemas: slices.Sorted(slices.Values(schemas))}
	old, tracked := c.history.Outputs[path]
	differentOwner := stage != "constants" && !slices.Equal(old.Schemas, item.Schemas)
	if tracked && !old.Retired && (old.Stage != stage || differentOwner || c.owns(old.Schemas) != c.owns(schemas)) {
		return fmt.Errorf("ambiguous auto_clean ownership of %q", path)
	}
	if !c.owns(schemas) {
		physical, err := filepath.Rel(c.root, r.dest)
		if err != nil {
			return err
		}
		resolved := filepath.ToSlash(physical)
		if err := c.checkOutputClaims(r.Path, r.dest); err != nil {
			return err
		}
		if previous, managed := c.history.Outputs[resolved]; managed && !previous.Retired && path != resolved {
			return fmt.Errorf("output %q aliases an auto_clean file", path)
		}
		return nil
	}
	if err := c.check(path, r.dest, item); err != nil {
		return err
	}
	if r.original != nil {
		if !tracked || old.Retired {
			return fmt.Errorf("auto_clean refuses to adopt untracked file %q: save and move known generated outputs aside before enabling cleanup", path)
		}
		if !c.opts.checking && old.SHA256 != digest(r.Existing) {
			return fmt.Errorf("auto_clean output %q changed during generation", path)
		}
	}
	if stage == "sqlc" && c.opts.DryRun {
		delete(c.pending, path)
		return nil
	}
	if stage == "crud" && !bytes.HasSuffix(r.Content, []byte(queryFooter)) {
		r.setContent(append(r.Content, queryFooter...))
	}
	if !item.generated(path, r.Content) {
		return fmt.Errorf("unexpected auto_clean output format for %q", path)
	}
	item.SHA256 = digest(r.Content)
	c.history.Outputs[path] = item
	delete(c.pending, path)
	return nil
}

// Publish ownership last, inside the same rollback boundary as the files.
func (c *cleanupPlan) finish(results []GenerationResult, dry bool) ([]GenerationResult, error) {
	for _, path := range slices.Sorted(maps.Keys(c.pending)) {
		item := c.history.Outputs[path]
		r := c.pending[path]
		if r.original != nil {
			r.Action = ActionDelete
			results = append(results, r)
		}
		if item.Stage == "crud" {
			item.Retired = true
			c.history.Outputs[path] = item
		} else {
			delete(c.history.Outputs, path)
		}
	}
	if dry || len(c.enabled) == 0 {
		return results, nil
	}
	data, err := c.history.encode()
	if err != nil {
		return nil, err
	}
	if c.file.dest != filepath.Join(c.root, ".pgxgen", manifestName(c.history.Config)) {
		return nil, errors.New("unsafe auto_clean manifest path")
	}
	c.file.setContent(data)
	return append(results, c.file), nil
}

// Inspect the immediate neighbors of retiring SQL even when their package
// has disappeared. A CRUD-only run also needs to check the current query
// sources before releasing ownership of a file from a previous directory.
func (c *cleanupPlan) checkQueryAliases(ctx context.Context, inputs []*schemaInput, stale map[string]bool) error {
	if len(stale) == 0 {
		return nil
	}
	obsolete := make(map[int64][]existingOutput)
	directories := make(map[string]bool)
	for path, r := range c.pending {
		if stale[r.dest] && r.original != nil {
			size := r.original.Size()
			obsolete[size] = append(obsolete[size], existingOutput{path: path, info: r.original})
			directories[filepath.Dir(r.dest)] = true
		}
	}
	if len(obsolete) == 0 {
		return nil
	}
	check := func(file string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if stale[file] {
			return nil
		}
		info, err := os.Stat(file)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, old := range obsolete[info.Size()] {
			if os.SameFile(old.info, info) {
				return fmt.Errorf("SQL input %q aliases obsolete output %q", file, old.path)
			}
		}
		return nil
	}
	for _, dir := range slices.Sorted(maps.Keys(directories)) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
				continue
			}
			if err := check(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	sources := make(map[string]bool)
	for _, in := range inputs {
		// Prepared sqlc entries perform their own input checks in SelectQueries.
		if in.sqlc != nil {
			continue
		}
		for _, table := range in.tables {
			if source := table.QueriesDir; source != "" {
				sources[source] = true
			}
		}
		if sqlc := in.schema.Sqlc; sqlc != nil {
			for _, pkg := range sqlc.Packages {
				for _, source := range pkg.Queries {
					if source != "" {
						sources[source] = true
					}
				}
			}
			if d := in.schema.Defaults; len(in.tables) == 0 && len(sqlc.Packages) == 0 && d != nil && d.QueriesDir != "" {
				sources[d.QueriesDir] = true
			}
		}
		for _, query := range in.schema.CustomQueries {
			dir := query.OutputDir
			if dir == "" {
				dir = in.schema.ResolveQueriesDir(query.Table)
			}
			if dir != "" {
				sources[dir] = true
			}
		}
	}
	for _, source := range slices.Sorted(maps.Keys(sources)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		files, err := sqlcgen.QueryFiles(c.configDir, source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, file := range files {
			// Resolve parent aliases without hiding a symlink at the file itself.
			dir, err := outputpath.Resolve("", filepath.Dir(file))
			if err != nil {
				return err
			}
			if directories[dir] {
				continue
			}
			if err := check(filepath.Join(dir, filepath.Base(file))); err != nil {
				return err
			}
		}
	}
	return nil
}
