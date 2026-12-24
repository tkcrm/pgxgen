//go:build unix

package cli_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

func TestGenerateInterrupt(t *testing.T) {
	// Send SIGINT only to this test's child, never to the test runner.
	if os.Getenv("PGXGEN_TEST_INTERRUPT") == "child" {
		err := cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "generate"})
		require.ErrorIs(t, err, context.Canceled)
		return
	}
	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(data), 0o600))
	}
	write("pgxgen.yaml", `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    sqlc: {defaults: {sql_package: database/sql}}
    tables: {users: {queries_dir: queries.sql, output_dir: store}}
`)
	write("schema.sql", "CREATE TABLE users (id integer PRIMARY KEY);")
	var sql strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&sql, "-- name: Read%d :one\nSELECT id FROM users LIMIT 1;\n", i)
	}
	write("queries.sql", sql.String())
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestGenerateInterrupt$")
	cmd.Env = append(os.Environ(), "PGXGEN_TEST_INTERRUPT=child")
	cmd.Dir = root
	var output strings.Builder
	cmd.Stdout, cmd.Stderr = &output, &output
	require.NoError(t, cmd.Start())
	pattern := filepath.Join(root, ".pgxgen", "sqlc-run-*.yaml")
	require.Eventually(t, func() bool {
		files, _ := filepath.Glob(pattern)
		return len(files) == 1
	}, 10*time.Second, time.Millisecond)
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	err = cmd.Wait()
	require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
	require.NoError(t, err, "%s", output.String())
}
