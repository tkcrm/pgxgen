package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
	urfave "github.com/urfave/cli/v3"
)

// Deliberately run outside the project. The handwritten input and one schema
// have absolute paths. The other schema uses a relative Goose migration.
func TestCheckProject(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0o600))
	}
	ddl := "CREATE TABLE users(id INTEGER PRIMARY KEY);"
	write("goose.sql", "-- +goose Up\n"+ddl+"\n-- +goose Down\nDROP TABLE users;")
	write("plain.sql", ddl)
	write("list.sql", "-- name: ListUsers :many\nSELECT * FROM users;")
	write("go.mod", "module example.org/sample\n\ngo 1.27.0\n")
	write("project.yaml", fmt.Sprintf(`version: "2"
schemas:
  - name: a
    engine: sqlite
    schema_dir: goose.sql
    models: {output_dir: models, package_name: models, sql_package: database/sql}
    sqlc: {keep_generated_config: true}
    defaults: {constants: {include_column_names: true}}
    tables:
      users:
        queries_dir: q
        output_dir: store
        primary_column: id
        crud: {methods: {get: {}}}
    custom_queries:
      - {name: CountUsers, type: one, output_dir: q, sql: "SELECT count(*) FROM users;"}
  - name: b
    engine: sqlite
    schema_dir: %q
    sqlc: {}
    tables:
      users: {queries_dir: %q, output_dir: reader}
`, filepath.Join(root, "plain.sql"), filepath.Join(root, "list.sql")))
	path := filepath.Join(root, "project.yaml")
	run := func(ctx context.Context, command string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		app := cli.NewApp("test")
		app.Writer = &out
		// The embedded compiler returns an ExitCoder on bad SQL. Capture it here.
		app.ExitErrHandler = func(context.Context, *urfave.Command, error) {}
		err := app.Run(ctx, []string{"pgxgen", "--config", path, command})
		return out.String(), err
	}
	out, err := run(t.Context(), "check")
	require.ErrorContains(t, err, "generated files out of date")
	require.Contains(t, out, "missing reader/list.sql.go")
	require.Contains(t, out, "missing store/custom_countusers_gen.sql.go")
	require.Contains(t, out, "missing store/constants_gen.go")
	require.NotContains(t, out, root)
	require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
	_, err = run(t.Context(), "generate")
	require.NoError(t, err)
	out, err = run(t.Context(), "check")
	require.NoError(t, err)
	require.Contains(t, out, "up to date")
	write("q/users_gen.sql", "edited contents")
	write("reader/list.sql.go", "// edited")
	require.NoError(t, os.Remove(filepath.Join(root, "models", "models.go")))
	for range 2 {
		out, err = run(t.Context(), "check")
		require.ErrorContains(t, err, "generated files out of date")
		require.Equal(t, "missing models/models.go\nmodified q/users_gen.sql\nmodified reader/list.sql.go\n", out)
	}
	write("list.sql", "-- name: Broken :one\nSELECT missing FROM users;")
	out, err = run(t.Context(), "check")
	require.ErrorContains(t, err, "run sqlc for schema b")
	require.Empty(t, out)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = run(ctx, "check")
	require.ErrorIs(t, err, context.Canceled)
	data, err := os.ReadFile(filepath.Join(root, "q", "users_gen.sql"))
	require.NoError(t, err)
	require.Equal(t, "edited contents", string(data))
}
