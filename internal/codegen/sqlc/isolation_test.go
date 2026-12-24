package sqlc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func sqlcProject(t *testing.T, column string) (string, *config.SchemaConfig) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "queries"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte("CREATE TABLE users (id INTEGER PRIMARY KEY);"), 0o600))
	query := fmt.Sprintf("-- name: ListUsers :many\nSELECT %s FROM users;", column)
	require.NoError(t, os.WriteFile(filepath.Join(root, "queries", "list.sql"), []byte(query), 0o600))
	return root, &config.SchemaConfig{
		Name: "main", Engine: "sqlite", SchemaDir: "schema.sql",
		Defaults: &config.DefaultsConfig{QueriesDir: "queries", OutputDir: "store"},
		Tables:   map[string]config.TableConfig{"users": {}},
		Sqlc:     &config.SqlcConfig{Defaults: &config.SqlcDefaultsConfig{SqlPackage: "database/sql"}},
	}
}

func TestSQLCConfigIsolation(t *testing.T) {
	for _, column := range []string{"id", "missing"} {
		t.Run(column, func(t *testing.T) {
			root, schema := sqlcProject(t, column)
			dir := filepath.Join(root, ".pgxgen")
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "templates"), 0o755))
			files := map[string]string{"sqlc.yaml": "# handwritten\n", "templates/user.sql.tmpl": "template bytes\n"}
			for path, data := range files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, path), []byte(data), 0o600))
			}
			t.Chdir(root)
			for range 2 {
				err := NewGenerator(logger.New(), ".").Run(schema)
				if column == "missing" {
					var exit *exec.ExitError
					require.ErrorAs(t, err, &exit)
					require.Equal(t, 1, exit.ExitCode())
				} else {
					require.NoError(t, err)
					require.FileExists(t, filepath.Join(root, "store", "list.sql.go"))
				}
				for path, want := range files {
					data, err := os.ReadFile(filepath.Join(dir, path))
					require.NoError(t, err)
					require.Equal(t, want, string(data))
				}
				entries, err := os.ReadDir(dir)
				require.NoError(t, err)
				require.Len(t, entries, 2)
			}
		})
	}
}

func TestSQLCPreexistingDirectory(t *testing.T) {
	root, schema := sqlcProject(t, "id")
	dir := filepath.Join(root, ".pgxgen")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, NewGenerator(logger.New(), root).Run(schema))
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestSQLCSnapshots(t *testing.T) {
	root, schema := sqlcProject(t, "id")
	schema.Sqlc.KeepGeneratedConfig = true
	g := NewGenerator(logger.New(), root)
	dir := filepath.Join(root, ".pgxgen")
	for _, name := range []string{"one", "two", "one", "../" + strings.Repeat("verylong", 80)} {
		schema.Name = name
		require.NoError(t, g.Run(schema))
	}
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 3)
	for _, f := range files {
		require.Less(t, len(f.Name()), 100)
		require.Contains(t, f.Name(), "sqlc-")
		data, err := os.ReadFile(filepath.Join(dir, f.Name()))
		require.NoError(t, err)
		require.Contains(t, string(data), "../queries")
	}
	// Refuse to overwrite a user edit to a diagnostic snapshot.
	schema.Name = "one"
	matches, err := filepath.Glob(filepath.Join(dir, "sqlc-one-*.yaml"))
	require.NoError(t, err)
	require.Len(t, matches, 1)
	require.NoError(t, os.WriteFile(matches[0], []byte("edited"), 0o600))
	require.ErrorContains(t, g.Run(schema), matches[0])
	data, err := os.ReadFile(matches[0])
	require.NoError(t, err)
	require.Equal(t, "edited", string(data))
}
