package codegen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
	"gopkg.in/yaml.v3"
)

func TestInputConflictsBeforeWrites(t *testing.T) {
	for _, tc := range []struct {
		name, target, input, output string
		link                        func(string, string) error
	}{
		{"migration", "crud", "users_gen.sql", "users_gen.sql", nil},
		{"active config", "models", "pgxgen.yaml", "pgxgen.yaml", nil},
		{"linked config", "models", "pgxgen.yaml", "models.go", os.Symlink},
		{"custom query in another migration directory", "crud", "other/custom_read_gen.sql", "other/custom_read_gen.sql", nil},
		{"constants linked to migration", "constants", "other/schema.sql", "store/constants_gen.go", os.Link},
		{"sqlc support file", "sqlc", "other/schema.sql", "store/db.go", os.Symlink},
		{"sqlc query file", "sqlc", "pgxgen.yaml", "store/read.sql.go", os.Link},
		{"sqlc query case alias", "sqlc", "pgxgen.yaml", "store/read.SQL.Go", os.Symlink},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, path := setupTestProject(t)
			cfg := newTestConfig(false)
			s := &cfg.Schemas[0]
			s.Defaults = &config.DefaultsConfig{QueriesDir: "queries", OutputDir: "store"}
			switch tc.target {
			case "crud":
				if tc.input == "users_gen.sql" {
					s.SchemaDir = tc.input
					s.Defaults.QueriesDir = "queries/.."
				} else {
					s.CustomQueries = []config.CustomQueryConfig{{Name: "Read", Type: "many", SQL: "SELECT * FROM users;", OutputDir: "other"}}
				}
			case "models":
				s.Models = &config.ModelsConfig{PackageName: "types", OutputDir: ".", OutputFileName: tc.output}
			case "constants":
				s.Defaults.Constants = &config.ConstantsDefaultsConfig{IncludeColumnNames: true}
			case "sqlc":
				s.Sqlc = newTestConfig(true).Schemas[0].Sqlc
				require.NoError(t, os.Mkdir(filepath.Join(root, "queries"), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(root, "queries", "read.sql"), []byte("-- name: Read :many\nSELECT * FROM users;"), 0o600))
			}
			if filepath.Dir(tc.input) == "other" {
				cfg.Schemas = append(cfg.Schemas, config.SchemaConfig{Name: "other", Engine: "sqlite", SchemaDir: "other"})
			}
			input := filepath.Join(root, tc.input)
			require.NoError(t, os.MkdirAll(filepath.Dir(input), 0o700))
			if input != path {
				require.NoError(t, os.WriteFile(input, []byte(testSchemaSQL), 0o600))
			}
			data, err := yaml.Marshal(cfg)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, data, 0o600))
			cfg, err = config.LoadV2Config(path)
			require.NoError(t, err)
			if tc.link != nil {
				output := filepath.Join(root, tc.output)
				require.NoError(t, os.MkdirAll(filepath.Dir(output), 0o700))
				if err := tc.link(input, output); err != nil {
					t.Skip(err)
				}
				if tc.output == "store/read.SQL.Go" {
					if _, err := os.Stat(filepath.Join(root, "store", "read.sql.go")); os.IsNotExist(err) {
						t.Skip("case-sensitive filesystem")
					}
				}
			}
			o := NewOrchestrator(logger.New(), cfg, path)
			before := projectTree(t, root)
			check := func(err error) {
				t.Helper()
				require.Equal(t, before, projectTree(t, root))
				require.ErrorContains(t, err, filepath.Base(tc.input))
				require.ErrorContains(t, err, "output")
			}
			check(o.ValidateContext(t.Context()))
			_, err = o.Check(t.Context())
			check(err)
			_, err = o.Explain(t.Context(), "main.users")
			check(err)
			for _, targets := range [][]string{nil, {tc.target}} {
				for _, dry := range []bool{true, false} {
					_, err = o.Generate(t.Context(), GenerateOpts{Targets: targets, DryRun: dry})
					check(err)
				}
			}
		})
	}
}

func TestInputSharedQueryDirectory(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(false)
	s := &cfg.Schemas[0]
	s.Defaults = &config.DefaultsConfig{QueriesDir: s.SchemaDir}
	o := NewOrchestrator(logger.New(), cfg, path)
	for range 2 {
		_, err := o.Generate(t.Context(), GenerateOpts{})
		require.NoError(t, err)
	}
	drift, err := o.Check(t.Context())
	require.NoError(t, err)
	require.Empty(t, drift)
	conflict := filepath.Join(root, s.SchemaDir, "users_gen.sql")
	require.NoError(t, os.WriteFile(conflict, []byte("CREATE TABLE notes(id int);\n"), 0o600))
	before := projectTree(t, root)
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.Equal(t, before, projectTree(t, root))
	require.ErrorContains(t, err, "users_gen.sql")
}

func TestInputLinkAfterPlanning(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(false)
	cfg.Schemas[0].Models = &config.ModelsConfig{OutputDir: ".", PackageName: "types"}
	o := NewOrchestrator(logger.New(), cfg, path)
	plan, err := o.prepare(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	migration := filepath.Join(root, "sql", "migrations", "001_init.sql")
	if err := os.Symlink(migration, filepath.Join(root, "models.go")); err != nil {
		t.Skip(err)
	}
	before := projectTree(t, root)
	_, err = o.render(t.Context(), plan)
	require.ErrorContains(t, err, "001_init.sql")
	require.Equal(t, before, projectTree(t, root))
}

func TestInputParentAfterSymlink(t *testing.T) {
	for _, target := range []string{"models", "crud"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			root, path := setupTestProject(t)
			require.NoError(t, os.MkdirAll(filepath.Join(root, "real", "child"), 0o700))
			alias := filepath.Join(root, "alias")
			if err := os.Symlink(filepath.Join(root, "real", "child"), alias); err != nil {
				t.Skip(err)
			}
			raw := alias + filepath.FromSlash("/../")
			cfg := newTestConfig(false)
			s := &cfg.Schemas[0]
			if target == "models" {
				path = raw + "pgxgen.yaml"
				s.Models = &config.ModelsConfig{OutputDir: filepath.Join(root, "real"), OutputFileName: "pgxgen.yaml", PackageName: "types"}
			} else {
				s.SchemaDir = raw + "users_gen.sql"
				s.Defaults = &config.DefaultsConfig{QueriesDir: "real"}
				require.NoError(t, os.WriteFile(s.SchemaDir, []byte(testSchemaSQL), 0o600))
				require.NoError(t, os.WriteFile(filepath.Clean(s.SchemaDir), []byte("-- unrelated"), 0o600))
			}
			data, err := yaml.Marshal(cfg)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, data, 0o600))
			cfg, err = config.LoadV2Config(path)
			require.NoError(t, err)
			o := NewOrchestrator(logger.New(), cfg, path)
			before := projectTree(t, root)
			require.Error(t, o.ValidateContext(t.Context()))
			for _, dry := range []bool{true, false} {
				_, err := o.Generate(t.Context(), GenerateOpts{Targets: []string{target}, DryRun: dry})
				require.Equal(t, before, projectTree(t, root))
				require.Error(t, err)
			}
		})
	}
}

func TestInputHandwrittenQuery(t *testing.T) {
	root, _, o := queryProject(t, `    defaults: {queries_dir: queries, output_dir: second}
    models: {output_dir: queries, output_file_name: read.sql, package_name: models}
    sqlc: {defaults: {sql_package: database/sql}}
`)
	writeQuery(t, root, "queries/read.sql", "Read")
	before := projectTree(t, root)
	require.ErrorContains(t, o.Validate(), "read.sql")
	for _, targets := range [][]string{nil, {"models"}} {
		for _, dry := range []bool{true, false} {
			_, err := o.Generate(t.Context(), GenerateOpts{Targets: targets, DryRun: dry})
			require.Equal(t, before, projectTree(t, root))
			require.ErrorContains(t, err, "read.sql")
		}
	}
}
