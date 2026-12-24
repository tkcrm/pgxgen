package codegen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestCleanupSQLInMigrationDirectory(t *testing.T) {
	for _, kind := range []string{"crud", "custom", "schema alias", "other schema", "cleanup on reader", "no cleanup"} {
		t.Run(kind, func(t *testing.T) {
			root, path := setupTestProject(t)
			cfg := newTestConfig(false)
			s := &cfg.Schemas[0]
			s.Defaults = &config.DefaultsConfig{QueriesDir: s.SchemaDir, Crud: &config.CrudDefaultsConfig{AutoClean: true}}
			switch kind {
			case "custom":
				s.Tables = nil
				s.CustomQueries = []config.CustomQueryConfig{{Name: "Read", Type: "many", OutputDir: s.SchemaDir, SQL: "SELECT * FROM users;"}}
			case "schema alias":
				require.NoError(t, os.Symlink(s.SchemaDir, filepath.Join(root, "alias")))
				s.SchemaDir = "alias"
			case "other schema":
				s.SchemaDir = "sql/migrations/001_init.sql"
				cfg.Schemas = append(cfg.Schemas, outputSchema("other"))
			case "cleanup on reader", "no cleanup":
				s.SchemaDir = "sql/migrations/001_init.sql"
				s.Defaults.Crud = nil
				reader := outputSchema("reader")
				if kind == "cleanup on reader" {
					reader.Defaults = &config.DefaultsConfig{Crud: &config.CrudDefaultsConfig{AutoClean: true}}
				}
				reader.Models = &config.ModelsConfig{OutputDir: "models", PackageName: "models", SqlPackage: "database/sql"}
				cfg.Schemas = []config.SchemaConfig{reader, *s}
			}
			o := NewOrchestrator(logger.New(), cfg, path)
			before := projectTree(t, root)
			if kind == "cleanup on reader" || kind == "no cleanup" {
				_, err := o.Generate(t.Context(), GenerateOpts{Targets: []string{"models"}, DryRun: true})
				require.NoError(t, err)
			}
			check := func(err error) {
				t.Helper()
				if kind == "no cleanup" {
					require.ErrorContains(t, err, "reader")
					require.NotContains(t, err.Error(), "auto_clean")
				} else {
					require.ErrorContains(t, err, "auto_clean")
				}
				require.ErrorContains(t, err, "schema_dir")
				require.ErrorContains(t, err, "separate")
				require.Equal(t, before, projectTree(t, root))
			}
			for _, opts := range []GenerateOpts{{}, {}, {DryRun: true}, {Targets: []string{"crud"}}} {
				_, err := o.Generate(t.Context(), opts)
				check(err)
			}
			check(o.ValidateContext(t.Context()))
			_, err := o.Check(t.Context())
			check(err)
		})
	}
}

func TestCleanupSeparateMigrationInputs(t *testing.T) {
	for _, kind := range []string{"single file", "subdirectory", "unrelated cleanup"} {
		t.Run(kind, func(t *testing.T) {
			_, path := setupTestProject(t)
			cfg := newTestConfig(false)
			s := &cfg.Schemas[0]
			s.Defaults = &config.DefaultsConfig{QueriesDir: s.SchemaDir, Crud: &config.CrudDefaultsConfig{AutoClean: true}}
			switch kind {
			case "single file":
				s.SchemaDir = "sql/migrations/001_init.sql"
			case "unrelated cleanup":
				s.Defaults.Crud = nil
				other := outputSchema("other")
				other.SchemaDir = "sql/migrations/001_init.sql"
				other.Defaults = &config.DefaultsConfig{Crud: &config.CrudDefaultsConfig{AutoClean: true}}
				cfg.Schemas = append(cfg.Schemas, other)
			case "subdirectory":
				s.Defaults.QueriesDir = "sql/migrations/queries"
			}
			o := NewOrchestrator(logger.New(), cfg, path)
			for range 2 {
				_, err := o.Generate(t.Context(), GenerateOpts{})
				require.NoError(t, err)
			}
			drift, err := o.Check(t.Context())
			require.NoError(t, err)
			require.Empty(t, drift)
		})
	}
}
