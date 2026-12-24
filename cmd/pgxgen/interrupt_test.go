//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpdateInterrupt(t *testing.T) {
	c := project(t)
	c.reply = "blocked"
	c.interruptAt = "Checking for new version"
	stdout, stderr := c.run(t, 1, "update")
	require.Contains(t, stderr, "context canceled")
	require.NotContains(t, stdout, "Update complete")
}

func TestWatchInterrupt(t *testing.T) {
	c := project(t)
	require.NoError(t, os.WriteFile(filepath.Join(c.dir, "pgxgen.yaml"), []byte(`version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    models: {output_dir: models, package_name: models, sql_package: database/sql}
`), 0o600))
	schema := filepath.Join(c.dir, "schema.sql")
	const ddl = "CREATE TABLE users(id INTEGER PRIMARY KEY);"
	require.NoError(t, os.WriteFile(schema, []byte(ddl), 0o600))
	c.interruptAt = "watching for changes"
	stdout, stderr := c.run(t, 0, "watch")
	require.Contains(t, stdout, "watcher stopped")
	require.Empty(t, stderr)
	require.Equal(t, ddl, read(t, schema))
	require.NoDirExists(t, filepath.Join(c.dir, "models"))
}
