package sqlc

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/config"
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
