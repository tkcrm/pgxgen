package codegen_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestSharedSQLCPackage(t *testing.T) {
	for _, tc := range []struct {
		name         string
		defaults     config.DefaultsConfig
		sharedModels bool
	}{
		{"separate query directories", config.DefaultsConfig{QueriesDirPrefix: "sql", OutputDir: "store"}, false},
		{"shared query directory", config.DefaultsConfig{QueriesDir: "queries", OutputDir: "store"}, false},
		{"separate directories with shared models", config.DefaultsConfig{QueriesDirPrefix: "sql", OutputDir: "store"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/shop\n\ngo 1.27.0\n"), 0o644))
			const ddl = "CREATE TABLE a (id INTEGER PRIMARY KEY, name TEXT NOT NULL); CREATE TABLE b (id INTEGER PRIMARY KEY, name TEXT NOT NULL);"
			require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte(ddl), 0o644))
			table := config.TableConfig{PrimaryColumn: "id", Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"get": {}}}}
			schema := config.SchemaConfig{
				Name: "main", Engine: "sqlite", SchemaDir: "schema.sql",
				Defaults: &tc.defaults,
				Sqlc:     &config.SqlcConfig{Defaults: &config.SqlcDefaultsConfig{SqlPackage: "database/sql", EmitInterface: true}, KeepGeneratedConfig: true},
				Tables:   map[string]config.TableConfig{"a": table, "b": table},
			}
			if tc.sharedModels {
				schema.Models = &config.ModelsConfig{OutputDir: "models", PackageName: "models", SqlPackage: "database/sql"}
			}
			cfg := &config.V2Config{Version: "2", Schemas: []config.SchemaConfig{schema}}
			orch := codegen.NewOrchestrator(logger.New(), cfg, filepath.Join(root, "pgxgen.yaml"))
			generate := func() map[string]string {
				t.Helper()
				_, err := orch.Generate(t.Context(), codegen.GenerateOpts{})
				require.NoError(t, err)
				files := map[string]string{}
				require.NoError(t, fs.WalkDir(os.DirFS(root), ".", func(path string, entry fs.DirEntry, err error) error {
					if err != nil || entry.IsDir() {
						return err
					}
					data, err := os.ReadFile(filepath.Join(root, path))
					files[path] = string(data)
					return err
				}))
				return files
			}
			first := generate()
			require.Contains(t, first["store/querier.go"], "GetA(")
			require.Contains(t, first["store/querier.go"], "GetB(")
			if tc.sharedModels {
				require.Contains(t, first["store/querier.go"], `"example.org/shop/models"`)
				require.NotContains(t, first, "store/models.go")
			}
			require.Equal(t, first, generate())

			cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}
