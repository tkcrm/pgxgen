package sqlc

import (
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
		_, err = buildEntries(dir, s)
		return nil, err
	}
	cfg, err := buildSQLCConfig(configDir, s)
	if err != nil {
		return nil, err
	}
	return &PreparedConfig{cfg: cfg, schema: s}, nil
}

// CheckQuerySource accepts handwritten SQL as well as files produced before
// this schema's sqlc invocation. A glob can select a file or a directory.
func CheckQuerySource(configDir, source string, planned map[string]bool) error {
	pattern, err := outputpath.Resolve(configDir, source)
	if err != nil {
		return err
	}
	if planned[pattern] {
		return nil
	}
	if strings.ContainsAny(pattern, "*?[]") {
		for path := range planned {
			match, err := filepath.Match(pattern, path)
			if err != nil {
				return err
			}
			if match {
				return nil
			}
		}
	}
	files, err := queryFiles(configDir, queryPaths{source})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(files) > 0 {
		return nil
	}
	return fmt.Errorf("no SQL queries found or planned for %q", source)
}
