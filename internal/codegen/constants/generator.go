// Package constants generates typed SQL names without runtime dependencies.
package constants

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/gopackage"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

type table struct {
	name    string
	goName  string
	columns []column
}

type column struct {
	name   string
	goName string
}

// Generator groups all schemas by output directory so each file is written once.
type Generator struct {
	packages map[string]*group
}

type group struct {
	path    string
	tables  []table
	schemas []string
}

func (g *Generator) AddSchema(configDir string, schema *config.SchemaConfig, cat *catalog.Catalog) error {
	if g.packages == nil {
		g.packages = make(map[string]*group)
	}
	defaultColumns := schema.Defaults != nil && schema.Defaults.Constants != nil && schema.Defaults.Constants.IncludeColumnNames
	renames := naming.Renames(schema.Renames())
	for _, key := range slices.Sorted(maps.Keys(schema.Tables)) {
		cfg := schema.Tables[key]
		if cfg.Constants == nil && !defaultColumns {
			continue
		}
		includeColumns := defaultColumns
		if cfg.Constants != nil && cfg.Constants.IncludeColumnNames != nil {
			includeColumns = *cfg.Constants.IncludeColumnNames
		}

		parts := config.ParseTableKey(key)
		dir := cmp.Or(cfg.OutputDir, schema.ResolveOutputDir(parts.GoName()))
		if dir == "" {
			continue
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(configDir, dir)
		}
		dir, err := filepath.Abs(dir)
		if err != nil {
			return fmt.Errorf("resolve output directory for %q: %w", key, err)
		}

		keyDir, err := outputpath.Resolve("", dir)
		if err != nil {
			return fmt.Errorf("resolve output directory for %q: %w", key, err)
		}
		entry := table{name: parts.SQLTableName(), goName: renames.Resolve(parts.GoName())}
		if includeColumns {
			t := cat.FindTable(key)
			if t == nil {
				return fmt.Errorf("table %q not found in schema", key)
			}
			for _, col := range t.Columns {
				entry.columns = append(entry.columns, column{name: col.Name, goName: renames.Resolve(col.Name)})
			}
		}
		pkg := g.packages[keyDir]
		if pkg == nil {
			pkg = &group{path: filepath.Join(dir, "constants_gen.go")}
			g.packages[keyDir] = pkg
		}
		pkg.tables = append(pkg.tables, entry)
		if !slices.Contains(pkg.schemas, schema.Name) {
			pkg.schemas = append(pkg.schemas, schema.Name)
		}
	}
	return nil
}

type File struct {
	Path    string
	Content []byte
	Schemas []string
}

// Files validates all output before the caller writes any constants.
func (g *Generator) Files() ([]File, error) { return g.FilesForPackages(nil) }

// FilesForPackages uses the package planned by models or sqlc even on the first run.
func (g *Generator) FilesForPackages(packages map[string]string) ([]File, error) {
	files := make([]File, 0, len(g.packages))
	for _, dir := range slices.Sorted(maps.Keys(g.packages)) {
		group := g.packages[dir]
		pkg := packages[dir]
		if pkg == "" {
			entries, err := os.ReadDir(dir)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("read constants directory: %w", err)
			}
			existing, err := gopackage.Find(dir, entries, filepath.Base(group.path))
			if err != nil {
				return nil, fmt.Errorf("detect package for %s: %w", group.path, err)
			}
			pkg = cmp.Or(existing, filepath.Base(filepath.Dir(group.path)))
		}
		schemas := strings.Join(group.schemas, ", ")
		data, err := render(pkg, group.tables)
		if err != nil {
			return nil, fmt.Errorf("generate constants %s for schemas [%s]: %w", group.path, schemas, err)
		}
		files = append(files, File{Path: group.path, Content: data, Schemas: group.schemas})
	}
	return files, nil
}
