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
	for _, settings := range schema.ResolvedTables() {
		if err := g.AddTable(configDir, schema, settings, cat.FindTable(settings.Key)); err != nil {
			return err
		}
	}
	return nil
}

// AddTable groups one already-resolved catalog table by physical package.
func (g *Generator) AddTable(configDir string, schema *config.SchemaConfig, settings config.TableSettings, source *catalog.Table) error {
	if !settings.Constants || settings.OutputDir == "" {
		return nil
	}
	if g.packages == nil {
		g.packages = make(map[string]*group)
	}
	key, dir := settings.Key, settings.OutputDir
	parts := config.ParseTableKey(key)
	renames := naming.Renames(schema.Renames())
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
	if settings.IncludeColumnNames {
		if source == nil {
			return fmt.Errorf("table %q not found in schema", key)
		}
		for _, col := range source.Columns {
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
	return nil
}

// Package contains validated declarations for a single constants file.
type Package struct {
	Dir, Path, Name string
	Schemas         []string
	tables          []table
}

func (p Package) Render() ([]byte, error) {
	return renderValidated(p.Name, p.tables)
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
	groups, err := g.Plan(packages)
	if err != nil {
		return nil, err
	}
	files := make([]File, 0, len(groups))
	for _, group := range groups {
		data, err := group.Render()
		if err != nil {
			return nil, err
		}
		files = append(files, File{Path: group.Path, Content: data, Schemas: group.Schemas})
	}
	return files, nil
}

// Plan resolves package names and validates declarations without rendering Go.
func (g *Generator) Plan(packages map[string]string) ([]Package, error) {
	groups := make([]Package, 0, len(g.packages))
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
		if err := validate(pkg, group.tables); err != nil {
			return nil, fmt.Errorf("generate constants %s for schemas [%s]: %w", group.path, schemas, err)
		}
		groups = append(groups, Package{Dir: dir, Name: pkg, Path: group.path, Schemas: group.schemas, tables: group.tables})
	}
	return groups, nil
}
