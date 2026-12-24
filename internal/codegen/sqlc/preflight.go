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
)

// PreparedConfig groups packages before compilation. SelectQueries freezes
// their inputs once all schemas have registered their SQL outputs.
type PreparedConfig struct {
	cfg          *sqlcConfig
	schema       *config.SchemaConfig
	sourceTables map[string]config.TableSettings
}

// Prepare checks package grouping and resolves imports for a full run.
func Prepare(configDir string, s *config.SchemaConfig, dryRun bool) (*PreparedConfig, error) {
	return PrepareTables(configDir, s, s.ResolvedTables(), dryRun)
}

// PrepareTables accepts the same table settings used by the other generators.
// A preview groups packages without resolving module imports.
func PrepareTables(configDir string, s *config.SchemaConfig, tables []config.TableSettings, dryRun bool) (*PreparedConfig, error) {
	cfg, err := buildConfig(configDir, s, tables, dryRun)
	if err != nil {
		return nil, err
	}
	owners := make(map[string]config.TableSettings)
	for _, table := range tables {
		source := relFromPgxgenDir(table.QueriesDir)
		if _, ok := owners[source]; !ok {
			owners[source] = table
		}
	}
	return &PreparedConfig{cfg: cfg, schema: s, sourceTables: owners}, nil
}

// Output describes a grouped sqlc package before query compilation.
// Query-dependent files are owned by the package as a whole.
type Output struct {
	Dir   string
	Files []string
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
		outputs = append(outputs, Output{Dir: dir, Files: files})
	}
	return outputs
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
	entries := p.cfg.SQL[:0]
	for _, entry := range p.cfg.SQL {
		for _, source := range entry.Queries {
			if err := ctx.Err(); err != nil {
				return err
			}
			table := p.sourceTables[source]
			files, err := planned.files(dir, queryPaths{source})
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("table %q (%q): %w", table.Key, table.QueriesDir, err)
			}
			if len(files) == 0 {
				matches, err := removed.match(resolveDir(dir, source), false)
				if err != nil {
					return fmt.Errorf("table %q (%q): %w", table.Key, table.QueriesDir, err)
				}
				if len(matches) == 0 {
					return fmt.Errorf("table %q: no SQL queries found or planned for %q", table.Key, table.QueriesDir)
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
				if stale[dest] {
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
				if _, generated := planned[dest]; generated {
					// An empty template leaves existing SQL untouched. Remember
					// which inputs depend entirely on this run's rendered SQL.
					if _, err := os.Stat(dest); errors.Is(err, os.ErrNotExist) {
						if entry.plannedOnly == nil {
							entry.plannedOnly = make(map[string]bool)
						}
						entry.plannedOnly[file] = true
					} else if err != nil {
						return err
					}
				} else if removed != nil {
					info, err := os.Stat(dest)
					if err != nil {
						return err
					}
					if err := checkAlias(dest, info, "sqlc input"); err != nil {
						return err
					}
				}
				entry.selected = append(entry.selected, file)
			}
		}
		if len(entry.selected) == 0 {
			continue
		}
		entry.filtered = removed != nil
		entries = append(entries, entry)
	}
	p.cfg.SQL = entries
	return nil
}
