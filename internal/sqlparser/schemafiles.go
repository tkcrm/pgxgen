package sqlparser

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ResolveSchemaFiles expands a schema path (file or directory) into a sorted list of .sql files.
func ResolveSchemaFiles(schemaPath string) ([]string, error) {
	info, err := os.Stat(schemaPath)
	if err != nil {
		return nil, fmt.Errorf("schema path %s: %w", schemaPath, err)
	}

	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("expected a regular schema file at %q", schemaPath)
		}
		return []string{schemaPath}, nil
	}

	entries, err := os.ReadDir(schemaPath)
	if err != nil {
		return nil, fmt.Errorf("read schema dir %s: %w", schemaPath, err)
	}

	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if IsMigrationFile(e.Name()) {
			path := filepath.Join(schemaPath, e.Name())
			if !e.Type().IsRegular() {
				info, err := os.Stat(path)
				if err != nil {
					return nil, err
				}
				if !info.Mode().IsRegular() {
					return nil, fmt.Errorf("expected a regular schema file at %q", path)
				}
			}
			files = append(files, path)
		}
	}

	slices.Sort(files)
	return files, nil
}

// IsMigrationFile reports whether a filename is included in a schema directory.
func IsMigrationFile(name string) bool {
	name = strings.ToLower(name)
	return strings.HasSuffix(name, ".sql") && !strings.HasSuffix(name, ".down.sql")
}
