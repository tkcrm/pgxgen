package sqlc

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
	"golang.org/x/mod/modfile"
)

func resolveDir(dir, out string) string {
	if filepath.IsAbs(out) {
		return filepath.Clean(out)
	}
	return filepath.Join(dir, out)
}

// Resolve from the model directory, which can be outside the config directory
// or inside a nested module. The directory need not exist yet.
func modelsImportPath(configDir string, models *config.ModelsConfig) (string, error) {
	if models.PackagePath != "" {
		return models.PackagePath, nil
	}
	out := resolveDir(configDir, models.OutputDir)
	for dir := out; ; dir = filepath.Dir(dir) {
		file := filepath.Join(dir, "go.mod")
		data, err := os.ReadFile(file)
		if err == nil {
			module := modfile.ModulePath(data)
			if module == "" {
				return "", fmt.Errorf("cannot infer models.package_path: missing module directive in %s", file)
			}
			rel, err := filepath.Rel(dir, out)
			if err != nil {
				return "", err
			}
			return path.Join(module, filepath.ToSlash(rel)), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("read %s: %w", file, err)
		}
		if filepath.Dir(dir) == dir {
			return "", fmt.Errorf("no go.mod found for %s: set models.package_path", out)
		}
	}
}

// sqlc reserves the alias "models" for the shared package. Only adjust the
// query-side copy of an override, so models can refer to their own types.
func queryGoType(value any, models *config.ModelsConfig, modelsImport string) any {
	if models == nil || modelsImport == "" {
		return value
	}

	var spec map[string]any
	switch v := value.(type) {
	case string:
		spec = map[string]any{"type": v}
		if prefix, name, ok := strings.CutLast(v, "."); ok {
			imp, pointer := strings.CutPrefix(prefix, "*")
			spec["import"], spec["type"] = imp, name
			if pointer {
				spec["pointer"] = true
			}
		}
	case map[string]any:
		spec = maps.Clone(v)
	default:
		return value
	}

	imp, _ := spec["import"].(string)
	if imp != "" {
		pkg, _ := spec["package"].(string)
		if imp == modelsImport {
			spec["package"] = "models"
			return spec
		}
		if pkg == "models" || (pkg == "" && path.Base(imp) == "models") {
			spec["package"] = "externalmodels"
			return spec
		}
		return value
	}

	// Older configs use both {type: '*Code'} and {type: Code, pointer: true}.
	name, _ := spec["type"].(string)
	base := strings.TrimLeft(name, "[]*")
	if base == "" || !slices.Contains(models.CustomTypes, base) {
		return value
	}
	// sqlc adds output_models_import whenever a type references models.*.
	// Keep nested pointer/slice prefixes in front of the package qualifier.
	spec["type"] = strings.TrimSuffix(name, base) + "models." + base
	return spec
}

// CheckViews checks packages still active after selecting queries.
func (p *PreparedConfig) CheckViews(cat *catalog.Catalog) error {
	if len(p.cfg.SQL) == 0 {
		return nil
	}
	return checkViews(p.schema, cat)
}

// CheckStandaloneViews protects existing clients during "generate models".
// Only inspect routes when a shared model would be incompatible. Standalone
// model generation does not require complete sqlc inputs or a Go module.
func CheckStandaloneViews(dir string, s *config.SchemaConfig, cat *catalog.Catalog, planned QueryOverlay) error {
	issue := checkViews(s, cat)
	if issue == nil {
		return nil
	}
	routes, err := activeRoutes(dir, s, s.ResolvedTables(), planned)
	if err != nil || len(routes) == 0 {
		return err
	}
	return issue
}

// SQLite updates dependent views when renaming a base column, while
// sqlc retains the original names.
func checkViews(s *config.SchemaConfig, cat *catalog.Catalog) error {
	cfg := s.Models
	if s.Engine != "sqlite" || cfg == nil || s.Sqlc == nil {
		return nil
	}
	renames := naming.Renames(s.Renames())
	for _, schema := range cat.Schemas {
		for _, view := range schema.Views {
			if slices.Contains(cfg.SkipTables, view.Name) {
				continue
			}
			for i, old := range view.SQLCColumns {
				if i < len(view.Columns) {
					col := view.Columns[i]
					if renames.Resolve(old) == renames.Resolve(cmp.Or(col.SQLCName, col.Name)) {
						continue
					}
				}
				return fmt.Errorf("SQLite view %q: sqlc still expects column %q in shared models; use DROP VIEW and CREATE VIEW after RENAME COLUMN in the migration", view.Name, old)
			}
		}
	}
	return nil
}
