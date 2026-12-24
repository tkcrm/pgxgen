package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

func TestCommandsRejectUnknownOptions(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: queries, output_dir: store}
    tables:
      users:
        primary_colum: id
        crud: {methods: {delete: {}}}
`

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"validate", []string{"validate"}},
		{"generate", []string{"generate"}},
		{"dry run", []string{"generate", "--dry-run"}},
		{"watch", []string{"watch"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "pgxgen.yaml")
			require.NoError(t, os.WriteFile(path, []byte(cfg), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte("CREATE TABLE users (id INTEGER PRIMARY KEY);"), 0o644))

			// A regression must not leave watch running indefinitely.
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			args := append([]string{"pgxgen", "--config", path}, tc.args...)
			err := cli.NewApp("test").Run(ctx, args)
			files, readErr := os.ReadDir(dir)
			require.NoError(t, readErr)
			require.Len(t, files, 2, "unexpected output in the project")
			require.ErrorContains(t, err, path)
			require.ErrorContains(t, err, "line 9")
			require.ErrorContains(t, err, "schemas[0].tables.users.primary_colum")
			require.ErrorContains(t, err, "primary_column")
		})
	}
}
