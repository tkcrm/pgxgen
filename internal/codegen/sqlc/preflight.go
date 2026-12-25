package sqlc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/engine"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
)

// PreparedConfig groups packages before compilation. SelectQueries freezes
// their inputs once all schemas have registered their SQL outputs.
type PreparedConfig struct {
	cfg        *sqlcConfig
	schema     *config.SchemaConfig
	sources    map[string]queryRoute
	migrations []string
}

// Prepare checks package grouping and resolves imports for a full run.
func Prepare(configDir string, s *config.SchemaConfig) (*PreparedConfig, error) {
	prepared, err := PrepareTables(configDir, s, s.ResolvedTables(), false, nil, nil)
	if err != nil || len(prepared.cfg.SQL) == 0 {
		return prepared, err
	}
	// Standalone callers have no generation plan to supply the file list.
	prepared.migrations, err = sqlparser.ResolveSchemaFiles(resolveDir(configDir, s.SchemaDir))
	if err != nil {
		return nil, err
	}
	return prepared, nil
}

// PrepareTables uses the same table settings and ordered migrations as the catalog.
// Explain can inspect routes without resolving module imports.
func PrepareTables(configDir string, s *config.SchemaConfig, tables []config.TableSettings, routesOnly bool, planned QueryOverlay, migrations []string) (*PreparedConfig, error) {
	dir, err := filepath.Abs(configDir)
	if err != nil {
		return nil, fmt.Errorf("resolve config directory: %w", err)
	}
	routes, err := activeRoutes(dir, s, tables, planned)
	if err != nil {
		return nil, err
	}
	cfg, err := buildConfig(dir, s, routes, routesOnly)
	if err != nil {
		return nil, err
	}
	owners := make(map[string]queryRoute)
	for _, route := range routes {
		source := relFromPgxgenDir(route.source)
		if _, ok := owners[source]; !ok {
			owners[source] = route
		}
	}
	return &PreparedConfig{cfg: cfg, schema: s, sources: owners, migrations: migrations}, nil
}

func activeRoutes(dir string, s *config.SchemaConfig, tables []config.TableSettings, planned QueryOverlay) ([]queryRoute, error) {
	routes, err := queryRoutes(dir, s, tables)
	if err != nil {
		return nil, err
	}
	// An empty default directory declares no package. Do not require a
	// models import (or a go.mod) until an input actually exists.
	if len(routes) == 1 && routes[0].optional && len(s.CustomQueries) == 0 {
		files, err := planned.files(dir, queryPaths{routes[0].source})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("defaults.queries_dir: %w", err)
		}
		if len(files) == 0 {
			routes = nil
		}
	}
	return routes, nil
}

// Output describes a grouped sqlc package before query compilation.
// Query-dependent files are owned by the package as a whole.
type Output struct {
	Name           string
	Driver         string
	ParameterLimit int
	Dir            string
	Files          []string
}

func (p *PreparedConfig) Outputs(configDir string) []Output {
	outputs := make([]Output, 0, len(p.cfg.SQL))
	for _, entry := range p.cfg.SQL {
		// Prepared output paths are relative to the temporary configuration.
		dir := resolveDir(filepath.Join(configDir, ".pgxgen"), entry.Gen.Go.Out)
		// Reserve optional batch and copy helpers before compiling any queries.
		files := []string{"db.go", "batch.go", "copyfrom.go"}
		if p.schema.Models == nil {
			files = append(files, "models.go")
		}
		if entry.Gen.Go.EmitInterface {
			files = append(files, "querier.go")
		}
		outputs = append(outputs, Output{Name: entry.Gen.Go.Package, Dir: dir, Files: files, Driver: cmp.Or(entry.Gen.Go.SqlPackage, "database/sql"), ParameterLimit: parameterLimit(entry.Gen.Go.QueryParameterLimit)})
	}
	return outputs
}

// QueryOutput uses the selected package and filename, including aliases
// collapsed during preflight. The destination is a physical SQL file path.
func (p *PreparedConfig) QueryOutput(configDir, dest string) (string, error) {
	for _, entry := range p.cfg.SQL {
		for _, file := range entry.selected {
			path, err := outputpath.Resolve("", file)
			if err != nil {
				return "", err
			}
			if path == dest || sameFile(path, dest) {
				dir := resolveDir(filepath.Join(configDir, ".pgxgen"), entry.Gen.Go.Out)
				return filepath.Join(dir, filepath.Base(file)+".go"), nil
			}
		}
	}
	return "", nil
}

// CheckBatchDriver uses the same sqlc defaults as the Go package builder.
// An omitted sql_package selects database/sql, independently of models.
func CheckBatchDriver(schema *config.SchemaConfig) error {
	eng, err := engine.New(schema.Engine)
	if err != nil {
		return err
	}
	return eng.CheckBatchCreate(cmp.Or(getDefaults(schema).SqlPackage, "database/sql"))
}

// SelectQueries freezes the input list before sqlc starts. A source may
// become empty only if it previously selected managed SQL. Remember removed
// paths separately so a handwritten replacement always remains visible.
func (p *PreparedConfig) SelectQueries(ctx context.Context, configDir string, planned, removed QueryOverlay, stale map[string]bool, checkAlias func(string, os.FileInfo, string) error) error {
	dir, err := filepath.Abs(filepath.Join(configDir, ".pgxgen"))
	if err != nil {
		return err
	}
	owners := make(map[string]string)
	seen := make(queryFiles)
	entries := p.cfg.SQL[:0]
	for _, entry := range p.cfg.SQL {
		filenames := make(queryFilenames)
		for _, source := range entry.Queries {
			if err := ctx.Err(); err != nil {
				return err
			}
			route := p.sources[source]
			files, err := planned.files(dir, queryPaths{source})
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%s (%q): %w", route.owner, route.source, err)
			}
			if len(files) == 0 {
				// A fixed defaults.queries_dir can be empty when custom
				// queries live elsewhere, or after the last one is removed.
				if route.optional {
					entry.filtered = true
					continue
				}
				matches, err := removed.match(resolveDir(dir, source), false)
				if err != nil {
					return fmt.Errorf("%s (%q): %w", route.owner, route.source, err)
				}
				if len(matches) == 0 {
					return fmt.Errorf("%s: no SQL queries found or planned for %q", route.owner, route.source)
				}
			}
			for _, file := range files {
				if err := ctx.Err(); err != nil {
					return err
				}
				dest, err := outputpath.Resolve("", file)
				if err != nil {
					return err
				}
				// Keep the spelling used by the rendering overlay when a
				// directory entry was discovered through a case alias.
				if key := planned.alias(dest); key != dest {
					dest, file = key, key
				}
				if stale[removed.alias(dest)] {
					// An input alias would be left dangling after cleanup.
					info, err := os.Lstat(file)
					if err != nil {
						return err
					}
					if info.Mode()&os.ModeSymlink != 0 {
						return fmt.Errorf("sqlc input %q links to obsolete output %q", file, dest)
					}
					continue
				}
				info, err := os.Stat(dest)
				_, generated := planned[dest]
				if generated && errors.Is(err, os.ErrNotExist) {
					// An empty template may omit a file planned for this run.
					if entry.plannedOnly == nil {
						entry.plannedOnly = make(map[string]bool)
					}
					entry.plannedOnly[file] = true
				} else if err != nil {
					return err
				} else if !generated && checkAlias != nil {
					if err := checkAlias(dest, info, "sqlc input"); err != nil {
						return err
					}
				}
				key := seen.key(dest, info)
				if previous, found := owners[key]; found {
					if previous != entry.Gen.Go.Out {
						return fmt.Errorf("query file %q has conflicting destinations %q and %q", file, previous, entry.Gen.Go.Out)
					}
					entry.filtered = true
					continue
				}
				if err := filenames.add(file); err != nil {
					return err
				}
				owners[key] = entry.Gen.Go.Out
				entry.selected = append(entry.selected, file)
			}
		}
		if len(entry.selected) == 0 {
			continue
		}
		entry.filtered = entry.filtered || removed != nil
		entries = append(entries, entry)
	}
	p.cfg.SQL = entries
	return nil
}
