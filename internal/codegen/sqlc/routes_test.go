package sqlc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestMatchesQuery(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		source string
		want   bool
	}{
		{"sql", false},
		{"sql/users", true},
		{"sql/users/get.sql", true},
		{"sql/users/other.sql", false},
		{"sql/*/*.sql", true},
		{"sql/*/list*.sql", false},
		{"sql/*", true},
	} {
		got, err := MatchesQuery(dir, tc.source, "sql/users/get.sql")
		require.NoError(t, err)
		require.Equal(t, tc.want, got, tc.source)
	}
	for _, file := range []string{"sql/.hidden.sql", "sql/get.down.sql", "sql/query.SQL", "sql/README"} {
		matched, err := MatchesQuery(dir, "sql", file)
		require.NoError(t, err)
		require.False(t, matched)
	}
	_, err := MatchesQuery(dir, "sql/[", "sql/users/get.sql")
	require.Error(t, err)
}

func TestRouteAliases(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"sql", "users", "store"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0o700))
	}
	if err := os.Symlink(filepath.Join(root, "users"), filepath.Join(root, "sql", "alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.NoError(t, os.Symlink(filepath.Join(root, "store"), filepath.Join(root, "linked")))
	schema := &config.SchemaConfig{
		Sqlc: &config.SqlcConfig{
			Defaults: &config.SqlcDefaultsConfig{QueryParameterLimit: new(2)},
			Packages: []config.SqlcPackageConfig{
				{Queries: []string{"sql/*/*.sql"}, OutputDir: "store"},
				{Queries: []string{"other"}, OutputDir: "linked"},
				{Queries: []string{"elsewhere"}, OutputDir: "reports", QueryParameterLimit: new(0)},
			},
		},
		CustomQueries: []config.CustomQueryConfig{{Name: "Find", OutputDir: "users"}},
	}
	cfg, err := buildSQLCConfig(root, schema)
	require.NoError(t, err)
	require.Len(t, cfg.SQL, 2)
	require.Equal(t, queryPaths{filepath.Join("..", "sql", "*", "*.sql"), filepath.Join("..", "other")}, cfg.SQL[0].Queries)
	require.Equal(t, 2, *cfg.SQL[0].Gen.Go.QueryParameterLimit)
	require.Equal(t, 0, *cfg.SQL[1].Gen.Go.QueryParameterLimit)
	schema.Sqlc.Packages[1].QueryParameterLimit = new(1)
	_, err = buildSQLCConfig(root, schema)
	require.ErrorContains(t, err, "query_parameter_limit")
	require.ErrorContains(t, err, "sqlc.packages[0]")
	require.ErrorContains(t, err, "sqlc.packages[1]")
}
