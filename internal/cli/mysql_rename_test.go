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

func TestMySQLRenamedColumnGeneration(t *testing.T) {
	dir := t.TempDir()
	write := func(file, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600))
	}
	read := func(file string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, file))
		require.NoError(t, err)
		return string(data)
	}
	run := func(args ...string) error {
		t.Helper()
		return cli.NewApp("test").Run(t.Context(), append([]string{"pgxgen", "--config", filepath.Join(dir, "pgxgen.yaml")}, args...))
	}
	write("go.mod", "module example.org/ledger\n\ngo 1.27.0\n")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "schema"), 0o700))
	write("schema/001.sql", "CREATE TABLE accounts (id BIGINT UNSIGNED NOT NULL PRIMARY KEY, status VARCHAR(40), KEY by_status (status));")
	write("schema/002.sql", "ALTER TABLE accounts RENAME COLUMN `status` TO `state`;")
	write("schema/003.sql", "ALTER TABLE accounts MODIFY COLUMN state VARCHAR(64) NULL;")
	const cfg = `version: "2"
schemas:
  - name: main
    engine: mysql
    schema_dir: schema
    models: {output_dir: models, package_name: models, sql_package: database/sql}
    sqlc: {defaults: {sql_package: database/sql}}
    defaults: {queries_dir: queries, output_dir: store, constants: {include_column_names: true}}
    tables:
      accounts:
        primary_column: id
        crud: {methods: {get: {}, update: {skip_columns: [id]}}}
`
	write("pgxgen.yaml", cfg)
	require.NoError(t, run("generate", "models"))
	require.Contains(t, read("models/models.go"), "State sql.NullString")
	require.NotContains(t, read("models/models.go"), "Status")
	require.NoError(t, run("generate"))
	require.Contains(t, read("queries/accounts_gen.sql"), "state")
	require.NotContains(t, read("queries/accounts_gen.sql"), "status")
	require.Contains(t, read("store/constants_gen.go"), "ColumnAccountsState")
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	write("pgxgen.yaml", strings.Replace(cfg, "primary_column: id", "primary_column: status", 1))
	require.ErrorContains(t, run("validate"), "primary_column \"status\" not found")
}
