package codegen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const sharedViewModels = "    models: {output_dir: models, package_name: models, sql_package: database/sql}\n"

func TestSQLiteViewQueryRoutes(t *testing.T) {
	const view = "CREATE VIEW roster AS SELECT id, name FROM users;"
	const ddl = view + " ALTER TABLE users RENAME COLUMN name TO display_name;"
	for _, tc := range []struct{ name, routes string }{
		{"table", "    sqlc: {}\n    tables: {users: {queries_dir: queries, output_dir: store}}"},
		{"package", "    sqlc: {packages: [{queries: [queries/list.sql], output_dir: store}]}"},
		{"defaults", "    sqlc: {}\n    defaults: {queries_dir: queries, output_dir: store}"},
		{"custom", `    sqlc: {}
    defaults: {output_dir: store}
    custom_queries: [{name: List, type: many, output_dir: custom, sql: SELECT * FROM roster;}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, _, o := queryProject(t, sharedViewModels+tc.routes)
			modelsOnly := GenerateOpts{Targets: []string{"models"}}
			// Unfinished SQL inputs should not block compatible standalone models.
			_, err := o.Generate(t.Context(), modelsOnly)
			require.NoError(t, err)
			migration := filepath.Join(root, "sql", "migrations", "002.sql")
			if tc.name == "defaults" {
				require.NoError(t, os.WriteFile(migration, []byte(ddl), 0o600))
				// An empty implicit directory does not activate sqlc.
				_, err = o.Generate(t.Context(), GenerateOpts{})
				require.NoError(t, err)
				_, err = o.Generate(t.Context(), modelsOnly)
				require.NoError(t, err)
			}
			if tc.name != "custom" {
				require.NoError(t, os.Mkdir(filepath.Join(root, "queries"), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(root, "queries", "list.sql"), []byte("-- name: List :many\nSELECT * FROM roster;"), 0o600))
			}
			require.NoError(t, os.WriteFile(migration, []byte(view), 0o600))
			_, err = o.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(migration, []byte(ddl), 0o600))
			before := projectTree(t, root)
			require.ErrorContains(t, o.Validate(), `SQLite view "roster"`)
			runs := []GenerateOpts{{DryRun: true}, {}, modelsOnly}
			if tc.name != "custom" {
				runs = append(runs, GenerateOpts{Targets: []string{"sqlc"}})
			}
			for _, opts := range runs {
				_, err := o.Generate(t.Context(), opts)
				require.ErrorContains(t, err, "DROP VIEW")
				require.Equal(t, before, projectTree(t, root))
			}
			require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "003.sql"), []byte("DROP VIEW roster; CREATE VIEW roster AS SELECT id, display_name FROM users;"), 0o600))
			_, err = o.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			buildQueries(t, root)
		})
	}
}

func TestPostgresViewFunctionNames(t *testing.T) {
	root, _, o := queryProjectFor(t, "postgresql", sharedViewModels+`    sqlc:
      defaults: {sql_package: database/sql}
      packages: [{queries: [list.sql], output_dir: store}]
`)
	require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "002.sql"), []byte(`
CREATE VIEW roster AS SELECT name, count(id), upper(name), count(*) AS total FROM users GROUP BY name;
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "list.sql"), []byte("-- name: List :many\nSELECT * FROM roster;"), 0o600))
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	buildQueries(t, root)
	require.Contains(t, projectTree(t, root)["models/models.go"], "Total")
}
