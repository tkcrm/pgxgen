package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

func TestSQLiteRenamedColumnGeneration(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600))
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		return string(data)
	}
	run := func(action string) error {
		t.Helper()
		return cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", filepath.Join(dir, "pgxgen.yaml"), action})
	}
	write("go.mod", "module example.org/shop\n\ngo 1.27.0\n")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "migrations"), 0o700))
	write("migrations/001.sql", `
CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL, login TEXT NOT NULL);
CREATE VIEW roster AS SELECT * FROM users;
CREATE VIEW people AS SELECT id, name FROM users;
CREATE VIEW stable AS SELECT id, name AS title FROM users;
`)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "queries"), 0o700))
	write("queries/custom.sql", `-- name: ReadView :many
SELECT * FROM roster;
-- name: ReadPeople :many
SELECT * FROM people;
-- name: ReadStable :many
SELECT * FROM stable;
`)
	write("migrations/002.sql", `ALTER TABLE users RENAME COLUMN "name" TO "display_name"; ALTER TABLE users RENAME login TO loginName;`)
	const cfg = `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: migrations
    models: {output_dir: models, output_file_name: models.go, package_name: models, sql_package: database/sql}
    sqlc:
      defaults: {sql_package: database/sql}
    defaults:
      queries_dir: queries
      output_dir: store
      constants: {include_column_names: true}
    tables:
      users:
        primary_column: id
        crud: {methods: {get: {}, update: {}}}
`
	write("pgxgen.yaml", cfg)
	err := run("generate")
	require.ErrorContains(t, err, `SQLite view "roster"`)
	require.ErrorContains(t, err, "DROP VIEW")
	require.NoFileExists(t, filepath.Join(dir, "store", "custom.sql.go"))
	write("migrations/003.sql", `DROP VIEW roster; CREATE VIEW roster AS SELECT * FROM users;`)
	require.ErrorContains(t, run("generate"), `SQLite view "people"`)
	write("migrations/004.sql", `DROP VIEW people; CREATE VIEW people AS SELECT id, display_name FROM users;`)
	require.NoError(t, run("generate"))
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Contains(t, read("models/models.go"), "DisplayName")
	require.Contains(t, read("queries/users_gen.sql"), "display_name")
	require.Contains(t, read("store/constants_gen.go"), "ColumnUsersDisplayName")
	require.Contains(t, read("queries/users_gen.sql"), "loginName")
	require.Contains(t, read("store/constants_gen.go"), "loginName")

	write("pgxgen.yaml", strings.Replace(cfg, "primary_column: id", "primary_column: display_name", 1))
	require.NoError(t, run("validate"))
	write("pgxgen.yaml", strings.Replace(cfg, "primary_column: id", "primary_column: name", 1))
	require.ErrorContains(t, run("validate"), `primary_column "name" not found`)
}

func TestSQLiteStandaloneRenamedView(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pgxgen.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    models: {output_dir: models, package_name: models, sql_package: database/sql}
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(`
CREATE TABLE users(name TEXT);
CREATE VIEW roster AS SELECT name FROM users;
ALTER TABLE users RENAME name TO "new.title";
`), 0o600))
	require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "generate", "models"}))
	data, err := os.ReadFile(filepath.Join(dir, "models", "models.go"))
	require.NoError(t, err)
	require.Contains(t, string(data), "type Roster struct {\n\tNewTitle sql.NullString")
}
