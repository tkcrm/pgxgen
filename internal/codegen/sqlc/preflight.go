package sqlc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/config"
)

// PreparedConfig is built before any schema writes files. Query compilation
// still waits until the generated SQL is available on disk.
type PreparedConfig struct {
	cfg    *sqlcConfig
	schema *config.SchemaConfig
}

// Prepare checks package grouping and resolves imports for a full run.
func Prepare(configDir string, s *config.SchemaConfig, dryRun bool) (*PreparedConfig, error) {
	if dryRun {
		// Group destinations without requiring a Go module for the preview.
		dir, err := filepath.Abs(configDir)
		if err != nil {
			return nil, err
		}
		entries, err := buildEntries(dir, s)
		if err != nil {
			return nil, err
		}
		return &PreparedConfig{cfg: &sqlcConfig{SQL: entries}, schema: s}, nil
	}
	cfg, err := buildSQLCConfig(configDir, s)
	if err != nil {
		return nil, err
	}
	return &PreparedConfig{cfg: cfg, schema: s}, nil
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

// CheckQuerySource accepts handwritten SQL as well as files produced before
// this schema's sqlc invocation. A glob can select a file or a directory.
func CheckQuerySource(configDir, source string, planned map[string]bool) error {
	patterns, err := queryPatterns(resolveDir(configDir, source))
	if err != nil {
		return err
	}
	for _, pattern := range patterns {
		if planned[pattern.physical] {
			return nil
		}
		if !strings.ContainsAny(pattern.physical, "*?[]") {
			continue
		}
		for path := range planned {
			match, err := pattern.matches(path, path)
			if err != nil {
				return err
			}
			if match {
				return nil
			}
		}
	}
	files, err := QueryFiles(configDir, source)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(files) > 0 {
		return nil
	}
	return fmt.Errorf("no SQL queries found or planned for %q", source)
}

// CheckBatchDriver uses the same sqlc defaults as the Go package builder.
// An omitted sql_package selects database/sql, independently of models.
func CheckBatchDriver(schema *config.SchemaConfig) error {
	pkg := cmp.Or(getDefaults(schema).SqlPackage, "database/sql")
	switch schema.Engine {
	case "postgresql":
		if pkg == "pgx/v4" || pkg == "pgx/v5" {
			return nil
		}
		return fmt.Errorf("PostgreSQL :copyfrom requires sqlc.defaults.sql_package pgx/v4 or pgx/v5 (got %q). Use pgxgen generate crud for SQL only", pkg)
	case "mysql":
		return fmt.Errorf("MySQL :copyfrom requires sql_driver github.com/go-sql-driver/mysql, unavailable in pgxgen (sqlc.defaults.sql_package %q). Use pgxgen generate crud for SQL only", pkg)
	}
	return nil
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
			files, err := planned.files(dir, queryPaths{source})
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if len(files) == 0 {
				matches, err := removed.match(resolveDir(dir, source), false)
				if err != nil {
					return err
				}
				if len(matches) == 0 {
					return fmt.Errorf("no SQL queries found or planned for %q", source)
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
				if _, generated := planned[dest]; !generated {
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
		entries = append(entries, entry)
	}
	p.cfg.SQL = entries
	return nil
}
