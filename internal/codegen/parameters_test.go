package codegen_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// Build and call the actual sqlc method in an isolated module. Set
// PGXGEN_TEST_POSTGRES_DSN to run the same method against PostgreSQL too.
func TestPostgreSQLUpdateBalance(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a generated module")
	}
	dir := t.TempDir()
	copyFile := func(src, dst string) {
		t.Helper()
		data, err := os.ReadFile(src)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, dst), data, 0o600))
	}
	for _, file := range []string{"go.mod", "go.sum"} {
		copyFile(filepath.Join("..", "..", file), file)
	}
	const ddl = "CREATE TABLE users (id bigint PRIMARY KEY, balance bigint NOT NULL);"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(ddl), 0o600))
	path := filepath.Join(dir, "pgxgen.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: schema.sql
    sqlc:
      defaults: {sql_package: pgx/v5}
    defaults:
      queries_dir: queries
      output_dir: store
    tables:
      users:
        primary_column: id
        crud:
          methods:
            update:
              skip_columns: [id]
              column_values: {balance: "balance + $1"}
`), 0o600))
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	_, err = codegen.NewOrchestrator(logger.New(), cfg, path).Generate(t.Context(), codegen.GenerateOpts{})
	require.NoError(t, err)

	copyFile("testdata/update_balance_test.go", "store/update_balance_test.go")
	cmd := exec.CommandContext(t.Context(), "go", "test", "-mod=readonly", "-count=1", "-v", "./store")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	t.Logf("%s", output)
}
