package codegen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func outputSchema(name string) config.SchemaConfig {
	return config.SchemaConfig{Name: name, Engine: "sqlite", SchemaDir: "sql/migrations"}
}

func TestOutputConflictsBeforeWrites(t *testing.T) {
	for _, tc := range []struct{ kind, destination, left, right string }{
		{"models", "models/models.go", "alpha", "beta"},
		{"models and constants", "models/constants_gen.go", "models", "constants"},
		{"same sqlc package", "store", "alpha", "beta"},
		{"models and sqlc", "store", "models", "sqlc"},
		{"sqlc and models", "store", "sqlc", "models"},
		{"sqlc db directory", "store/db.go", "sqlc", "models"},
		{"sqlc db alias", "store/db.go", "sqlc", "constants"},
		{"crud and custom", "queries/custom_list_gen.sql", "crud", "custom"},
		{"multiple crud", "queries/users_gen.sql", "alpha", "beta"},
		{"custom", "queries/custom_list_gen.sql", "alpha", "beta"},
		{"file as directory", "models/models.go", "alpha", "beta"},
		{"duplicate constants", "store/constants_gen.go", "alpha", "beta"},
		{"alias models", "models/models.go", "alpha", "beta"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dir, path := setupTestProject(t)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "sql", "migrations", "002.sql"), []byte("CREATE TABLE custom_list(id INT PRIMARY KEY);"), 0o600))
			first, a, b := outputSchema("first"), outputSchema("alpha"), outputSchema("beta")
			first.Models = &config.ModelsConfig{OutputDir: "early", PackageName: "early"}
			model := func(dir string) *config.ModelsConfig {
				return &config.ModelsConfig{OutputDir: dir, PackageName: "models"}
			}
			queries := func(name, dir string) map[string]config.TableConfig {
				return map[string]config.TableConfig{name: {
					QueriesDir: dir, OutputDir: "store", PrimaryColumn: "id",
					Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"get": {}}},
				}}
			}
			custom := []config.CustomQueryConfig{{Name: "List", Type: "many", OutputDir: "queries", SQL: "SELECT * FROM users;"}}
			constants := func(dir string) map[string]config.TableConfig {
				return map[string]config.TableConfig{"users": {OutputDir: dir, Constants: &config.TableConstantsConfig{}}}
			}
			switch tc.kind {
			case "models", "alias models":
				a.Models = model("pkg/../models")
				b.Models = model(filepath.Join(dir, "models"))
				if tc.kind == "alias models" {
					if err := os.Symlink("models", filepath.Join(dir, "alias")); err != nil {
						t.Skip(err)
					}
					b.Models = model("alias")
				}
			case "models and constants":
				a.Models = model("models")
				a.Models.OutputFileName = "constants_gen.go"
				a.Tables = constants("./models")
			case "same sqlc package":
				a.Tables, b.Tables = queries("users", "qa"), queries("users", "qb")
				a.Sqlc, b.Sqlc = &config.SqlcConfig{}, &config.SqlcConfig{}
			case "models and sqlc":
				a.Models = model(filepath.Join(dir, "store"))
				b.Tables, b.Sqlc = queries("users", "qb"), &config.SqlcConfig{}
			case "sqlc and models", "sqlc db directory", "sqlc db alias":
				a.Tables, a.Sqlc = queries("users", "qa"), &config.SqlcConfig{}
				switch tc.kind {
				case "sqlc and models":
					b.Models = model("store")
				case "sqlc db directory":
					b.Models = model("store/db.go/models")
				case "sqlc db alias":
					b.Tables = constants("store")
					require.NoError(t, os.Mkdir(filepath.Join(dir, "store"), 0o700))
					if err := os.Symlink("db.go", filepath.Join(dir, "store", "constants_gen.go")); err != nil {
						t.Skip(err)
					}
				}
			case "crud and custom":
				a.Tables = queries("custom_list", "queries")
				b.CustomQueries = custom
			case "multiple crud":
				a.Tables, b.Tables = queries("users", "queries"), queries("users", "queries")
			case "custom":
				a.CustomQueries, b.CustomQueries = custom, custom
			case "file as directory":
				a.Models, b.Models = model("models"), model("models/models.go/nested")
			case "duplicate constants":
				a.Tables, b.Tables = constants("store"), constants("store")
			}
			file := filepath.Join(dir, tc.destination)
			if tc.destination == "store" {
				file = filepath.Join(file, "db.go")
			}
			skipFile := tc.kind == "file as directory" || tc.kind == "sqlc db directory"
			if !skipFile {
				require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
				require.NoError(t, os.WriteFile(file, []byte("original"), 0o600))
			}
			o := NewOrchestrator(logger.New(), &config.V2Config{Version: "2", Schemas: []config.SchemaConfig{first, a, b}}, path)
			validate := o.Validate()
			_, preview := o.Generate(t.Context(), GenerateOpts{DryRun: true})
			_, generate := o.Generate(t.Context(), GenerateOpts{})
			for _, err := range []error{validate, preview, generate} {
				require.ErrorContains(t, err, tc.destination)
				require.ErrorContains(t, err, tc.left)
				require.ErrorContains(t, err, tc.right)
				require.EqualError(t, err, validate.Error())
			}
			for _, name := range []string{"early", "qa", "qb", ".pgxgen"} {
				require.NoDirExists(t, filepath.Join(dir, name))
			}
			if skipFile {
				require.NoDirExists(t, filepath.Dir(file))
			} else {
				got, err := os.ReadFile(file)
				require.NoError(t, err)
				require.Equal(t, "original", string(got))
			}
		})
	}
}

func TestSharedConstantsAcrossDirectoryAliases(t *testing.T) {
	dir, path := setupTestProject(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "store"), 0o700))
	if err := os.Symlink("store", filepath.Join(dir, "alias")); err != nil {
		t.Skip(err)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sql", "migrations", "002.sql"), []byte("CREATE TABLE posts(id INT PRIMARY KEY);"), 0o600))
	a, b := outputSchema("a"), outputSchema("b")
	a.Tables = map[string]config.TableConfig{"users": {OutputDir: "store", Constants: &config.TableConstantsConfig{}}}
	b.Tables = map[string]config.TableConfig{"posts": {OutputDir: "alias", Constants: &config.TableConstantsConfig{}}}
	a.Models = &config.ModelsConfig{OutputDir: "store", PackageName: "domain"}
	o := NewOrchestrator(logger.New(), &config.V2Config{Version: "2", Schemas: []config.SchemaConfig{a, b}}, path)
	require.NoError(t, o.Validate())
	for _, dry := range []bool{true, false} {
		files, err := o.Generate(t.Context(), GenerateOpts{DryRun: dry})
		require.NoError(t, err)
		require.Len(t, files, 2)
		require.Contains(t, string(files[1].Content), "package domain")
		require.Contains(t, string(files[1].Content), "TableUsers")
		require.Contains(t, string(files[1].Content), "TablePosts")
	}
}

func TestOutputConflictsOnlySelectedTargets(t *testing.T) {
	dir, path := setupTestProject(t)
	cfg := newTestConfig(false)
	cfg.Schemas[0].Models = &config.ModelsConfig{OutputDir: "shared", PackageName: "shared"}
	second := outputSchema("second")
	second.Models = &config.ModelsConfig{OutputDir: "./shared", PackageName: "shared"}
	cfg.Schemas = append(cfg.Schemas, second)
	o := NewOrchestrator(logger.New(), cfg, path)
	_, err := o.Generate(t.Context(), GenerateOpts{Targets: []string{"models"}})
	require.ErrorContains(t, err, "models.go")
	_, err = o.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
	require.NoError(t, err)
	require.NoDirExists(t, filepath.Join(dir, "shared"))
	require.FileExists(t, filepath.Join(dir, "sql", "queries", "users", "users_gen.sql"))
}

func TestSQLCOutputAliases(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		hard       bool
	}{
		{"generated query", "users_gen.sql.go", false},
		{"handwritten query", "custom.sql.go", false},
		{"copyfrom support", "copyfrom.go", false},
		{"batch support", "batch.go", false},
		{"hard-linked db", "db.go", true},
		{"hard-linked query", "users_gen.sql.go", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, path := setupTestProject(t)
			cfg := newTestConfig(true)
			s := &cfg.Schemas[0]
			s.Defaults = &config.DefaultsConfig{QueriesDir: "queries", OutputDir: "store", Constants: &config.ConstantsDefaultsConfig{IncludeColumnNames: true}}
			require.NoError(t, os.Mkdir(filepath.Join(dir, "store"), 0o700))
			if tc.file == "custom.sql.go" {
				require.NoError(t, os.Mkdir(filepath.Join(dir, "queries"), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "queries", "custom.sql"), []byte("-- name: ReadUsers :many\nSELECT * FROM users;"), 0o600))
			}
			file := filepath.Join(dir, "store", tc.file)
			alias := filepath.Join(dir, "store", "constants_gen.go")
			require.NoError(t, os.WriteFile(file, []byte("before"), 0o600))
			link := os.Symlink
			if tc.hard {
				link = os.Link
			}
			if err := link(file, alias); err != nil {
				t.Skip(err)
			}
			o := NewOrchestrator(logger.New(), cfg, path)
			validation := o.Validate()
			_, preview := o.Generate(t.Context(), GenerateOpts{DryRun: true})
			_, generate := o.Generate(t.Context(), GenerateOpts{})
			for _, err := range []error{validation, preview, generate} {
				require.ErrorContains(t, err, tc.file)
				require.ErrorContains(t, err, "sqlc")
				require.ErrorContains(t, err, "constants")
			}
			got, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, "before", string(got))
			require.NoFileExists(t, filepath.Join(dir, "queries", "users_gen.sql"))
		})
	}
}

func TestSQLCOutputAsDirectory(t *testing.T) {
	for _, first := range []bool{true, false} {
		dir, path := setupTestProject(t)
		cfg := newTestConfig(true)
		cfg.Schemas[0].Defaults = &config.DefaultsConfig{QueriesDir: "queries", OutputDir: "store"}
		second := outputSchema("second")
		second.Models = &config.ModelsConfig{OutputDir: "store/users_gen.sql.go/nested", PackageName: "nested"}
		cfg.Schemas = append(cfg.Schemas, second)
		if first {
			cfg.Schemas[0], cfg.Schemas[1] = cfg.Schemas[1], cfg.Schemas[0]
		}
		o := NewOrchestrator(logger.New(), cfg, path)
		validation := o.Validate()
		_, preview := o.Generate(t.Context(), GenerateOpts{DryRun: true})
		_, generate := o.Generate(t.Context(), GenerateOpts{})
		for _, err := range []error{validation, preview, generate} {
			require.ErrorContains(t, err, "users_gen.sql.go")
			require.ErrorContains(t, err, "sqlc")
			require.ErrorContains(t, err, "models")
		}
		require.NoDirExists(t, filepath.Join(dir, "store"))
		require.NoDirExists(t, filepath.Join(dir, "queries"))
	}
}
