package cli_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

func TestGooseGeneration(t *testing.T) {
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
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
			write("go.mod", "module example.org/store\n\ngo 1.27.0\n")
			write("pgxgen.yaml", fmt.Sprintf(`version: "2"
schemas:
  - name: main
    engine: %s
    schema_dir: schema
    models: {output_dir: domain, package_name: domain, sql_package: database/sql}
    sqlc: {defaults: {sql_package: database/sql}}
    defaults: {queries_dir: queries, output_dir: store}
    tables:
      users:
        primary_column: id
        crud: {methods: {get: {}, update: {skip_columns: [id]}}}
`, engine))
			require.NoError(t, os.Mkdir(filepath.Join(dir, "schema"), 0o700))
			const first = `-- +goose Up
-- +goose StatementBegin
CREATE TABLE users (id INTEGER PRIMARY KEY, name VARCHAR(128) NOT NULL DEFAULT 'it''s a\\name
-- +goose Down
end');
-- +goose StatementEnd
-- +goose Down
DROP TABLE users;
`
			write("schema/.hidden.sql", first)
			write("schema/001.SQL", "-- +goose Up\nALTER TABLE users ADD COLUMN age INTEGER NOT NULL;\n   -- +goose Down\nDROP TABLE users;")
			write("schema/003.up.sql", "ALTER TABLE users ADD COLUMN title TEXT NOT NULL;")
			write("schema/003.down.sql", "DROP TABLE users;")
			for _, command := range []string{"validate", "generate", "generate"} {
				require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", filepath.Join(dir, "pgxgen.yaml"), command}))
			}
			require.Equal(t, first, read("schema/.hidden.sql"))
			require.Contains(t, read("domain/models.go"), "Age")
			require.Contains(t, read("queries/users_gen.sql"), "title")
			methods := read("store/users_gen.sql.go")
			require.Contains(t, methods, " GetUser(")
			require.Contains(t, methods, " UpdateUser(")
			require.Contains(t, methods, "Age")
			require.NoDirExists(t, filepath.Join(dir, ".pgxgen"))
			cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
		})
	}
}
