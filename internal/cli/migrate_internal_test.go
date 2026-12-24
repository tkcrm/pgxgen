package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestMigrateInPlaceReplacementFailure(t *testing.T) {
	const source = "sqlc: [{schema_dir: migrations}]\n"
	dir := t.TempDir()
	path := filepath.Join(dir, "pgxgen.yaml")
	require.NoError(t, os.WriteFile(path, []byte(source), 0o640))
	err := migrateInPlace(path, "", func(staged, target string) error {
		require.Equal(t, path, target)
		require.Equal(t, dir, filepath.Dir(staged))
		require.NotEqual(t, path, staged)
		cfg, err := config.LoadV2Config(staged)
		require.NoError(t, err)
		require.Equal(t, "migrations", cfg.Schemas[0].SchemaDir)
		return os.ErrPermission
	})
	require.ErrorIs(t, err, os.ErrPermission)
	for _, file := range []string{path, path + ".v1.bak"} {
		got, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, source, string(got))
	}
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 2, "staged file should be cleaned up")
}
