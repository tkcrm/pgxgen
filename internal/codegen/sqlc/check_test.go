package sqlc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestCheckAbsoluteSchema(t *testing.T) {
	root, s := sqlcProject(t, "id")
	s.SchemaDir = filepath.Join(root, "schema.sql")
	s.Sqlc.KeepGeneratedConfig = true
	require.NoError(t, NewGenerator(logger.New(), root).Run(s))
	matches, err := filepath.Glob(filepath.Join(root, ".pgxgen", "sqlc-*.yaml"))
	require.NoError(t, err)
	require.Len(t, matches, 1)
	data, err := os.ReadFile(matches[0])
	require.NoError(t, err)
	require.Contains(t, string(data), s.SchemaDir)
	require.Contains(t, string(data), filepath.Join("..", "queries"))
}

func TestCheckSQLCWorkspace(t *testing.T) {
	root, s := sqlcProject(t, "id")
	s.Sqlc.KeepGeneratedConfig = true
	g := NewGenerator(logger.New(), root)
	prepared, err := Prepare(root, s, false)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var scratch string
	g.invoke = func(ctx context.Context, path string) error {
		require.True(t, isSQLCWorker([]string{workerName, workerFlag, path}))
		scratch = filepath.Dir(filepath.Dir(path))
		// No transient files in the project, even while the worker is active.
		require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
		require.NoDirExists(t, filepath.Join(root, "store"))
		cancel()
		return ctx.Err()
	}
	_, err = g.RenderCheck(ctx, prepared, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.NotEmpty(t, scratch)
	require.NoDirExists(t, scratch)
	require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
}

func TestCheckRejectsProjectTemp(t *testing.T) {
	root, s := sqlcProject(t, "id")
	g := NewGenerator(logger.New(), root)
	prepared, err := Prepare(root, s, false)
	require.NoError(t, err)
	before, err := os.Stat(root)
	require.NoError(t, err)
	for _, temp := range []string{root, strings.ToUpper(root)} {
		for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
			t.Setenv(key, temp)
		}
		if info, err := os.Stat(os.TempDir()); err != nil || !os.SameFile(before, info) {
			continue
		}
		_, err = g.RenderCheck(t.Context(), prepared, nil)
		require.ErrorContains(t, err, "outside the project")
		after, err := os.Stat(root)
		require.NoError(t, err)
		require.Equal(t, before.ModTime(), after.ModTime())
	}
}
