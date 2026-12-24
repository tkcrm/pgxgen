package sqlc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// TestCleanupGeneratedConfig_RemovesEmptyDir verifies that cleanup
// removes the sqlc.yaml file and the .pgxgen directory when it is
// empty after the file is gone.
func TestCleanupGeneratedConfig_RemovesEmptyDir(t *testing.T) {
	tmp := t.TempDir()
	pgxgenDir := filepath.Join(tmp, ".pgxgen")
	sqlcPath := filepath.Join(pgxgenDir, "sqlc.yaml")
	require.NoError(t, os.MkdirAll(pgxgenDir, 0o755))
	require.NoError(t, os.WriteFile(sqlcPath, []byte("version: \"2\"\n"), 0o644))

	g := NewGenerator(logger.New(), tmp)
	g.cleanupGeneratedConfig(pgxgenDir, sqlcPath)

	assert.NoFileExists(t, sqlcPath)
	assert.NoDirExists(t, pgxgenDir)
}

// TestCleanupGeneratedConfig_PreservesNonEmptyDir verifies that the
// .pgxgen directory is kept when it contains user-created siblings
// (e.g. custom templates). Only the generated sqlc.yaml is removed.
func TestCleanupGeneratedConfig_PreservesNonEmptyDir(t *testing.T) {
	tmp := t.TempDir()
	pgxgenDir := filepath.Join(tmp, ".pgxgen")
	sqlcPath := filepath.Join(pgxgenDir, "sqlc.yaml")
	templatesDir := filepath.Join(pgxgenDir, "templates")
	require.NoError(t, os.MkdirAll(templatesDir, 0o755))
	require.NoError(t, os.WriteFile(sqlcPath, []byte("version: \"2\"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(templatesDir, "custom.tmpl"), []byte("x"), 0o644))

	g := NewGenerator(logger.New(), tmp)
	g.cleanupGeneratedConfig(pgxgenDir, sqlcPath)

	assert.NoFileExists(t, sqlcPath, "generated sqlc.yaml must be removed")
	assert.DirExists(t, pgxgenDir, ".pgxgen dir must be kept when it has other content")
	assert.DirExists(t, templatesDir, "user templates must be preserved")
}

// TestCleanupGeneratedConfig_MissingFileIsNoop verifies that cleanup
// does not error when the sqlc.yaml file was never written (e.g.
// an early error aborted Run before WriteFile).
func TestCleanupGeneratedConfig_MissingFileIsNoop(t *testing.T) {
	tmp := t.TempDir()
	pgxgenDir := filepath.Join(tmp, ".pgxgen")
	sqlcPath := filepath.Join(pgxgenDir, "sqlc.yaml")
	require.NoError(t, os.MkdirAll(pgxgenDir, 0o755))

	g := NewGenerator(logger.New(), tmp)
	g.cleanupGeneratedConfig(pgxgenDir, sqlcPath)

	assert.NoDirExists(t, pgxgenDir, "empty .pgxgen must still be removed")
}

func TestDuplicateQueryInSharedPackage(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte("CREATE TABLE users (id INTEGER PRIMARY KEY);"), 0o644))
	for _, dir := range []string{"users", "accounts"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, "queries", dir), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "queries", dir, dir+".sql"), []byte("-- name: Lookup :one\nSELECT id FROM users WHERE id = ?;\n"), 0o644))
	}
	schema := &config.SchemaConfig{
		Engine: "sqlite", SchemaDir: "schema.sql",
		Defaults: &config.DefaultsConfig{QueriesDirPrefix: "queries", OutputDir: "store"},
		Sqlc:     &config.SqlcConfig{Defaults: &config.SqlcDefaultsConfig{SqlPackage: "database/sql"}},
		Tables:   map[string]config.TableConfig{"users": {}, "accounts": {}},
	}
	err := NewGenerator(logger.New(), root).Run(schema)
	require.ErrorContains(t, err, "Lookup")
	require.ErrorContains(t, err, "accounts.sql")
	require.ErrorContains(t, err, "users.sql")
	require.NoDirExists(t, filepath.Join(root, "store"))
}

func TestCheckQueryNames(t *testing.T) {
	root := t.TempDir()
	write := func(filename, sql string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, filename), []byte(sql), 0o600))
	}
	const lookup = "-- name: Lookup :one\nSELECT 1;\n"
	write(".hidden.sql", lookup)
	write("rollback.down.sql", lookup)
	write("users.sql", lookup)
	write("posts.sql", "-- name: List :many\nSELECT 'hello\n-- name: Lookup :one\nworld';\n")
	entry := sqlcSQLEntry{Engine: "sqlite", Queries: queryPaths{"."}}
	require.NoError(t, prepareQueries(root, []sqlcSQLEntry{entry}))
	write("posts.sql", "-- name: List :many\nSELECT 1;\n/* name: Lookup :one */\nSELECT 2;\n")
	err := prepareQueries(root, []sqlcSQLEntry{entry})
	require.ErrorContains(t, err, "Lookup")
	require.ErrorContains(t, err, "users.sql")
	require.ErrorContains(t, err, "posts.sql")

	entry.Queries = queryPaths{"users.sql", "posts.sql"}
	require.ErrorContains(t, prepareQueries(root, []sqlcSQLEntry{entry}), "Lookup")
	entry.Queries = queryPaths{"*.sql"}
	require.ErrorContains(t, prepareQueries(root, []sqlcSQLEntry{entry}), "Lookup")
}

func TestSharedQueryAnnotations(t *testing.T) {
	for _, tc := range []struct {
		name, first, second, file string
		wantConflict              bool
	}{
		{"constant", "-- name: LookupA :one\nSELECT 1;", "-- name: lookupA :one\nSELECT 2;", "b.sql", true},
		{"reserved constant", "-- name: Select :one\nSELECT 1;", "-- name: Select_ :one\nSELECT 2;", "b.sql", true},
		{"case-sensitive extension", "-- name: LookupA :one\nSELECT 1;", "-- name: LookupA :one\nSELECT 2;", "rollback.DOWN.sql", true},
		{"adjacent strings", "-- name: LookupA :one\nSELECT 'a'\n'b';", "-- name: LookupA :one\nSELECT 2;", "b.sql", true},
		{"indented comment", "/* commentary */\n -- name: Lookup :one\n-- name: Actual :one\nSELECT 1;", "-- name: Lookup :one\nSELECT 2;", "b.sql", false},
		{"multiline comment", "/*\n name: Lookup :one\n*/\n-- name: Actual :one\nSELECT 1;", "-- name: Lookup :one\nSELECT 2;", "b.sql", false},
		{"annotation following multiline comment", "/*\n name: Lookup :one\n*/\n-- name: Actual :one\nSELECT 1;", "-- name: Actual :one\nSELECT 2;", "b.sql", true},
		{"trailing annotation", "-- name: LookupA :one\nSELECT 1;\n-- name: LookupB :one", "-- name: LookupB :one\nSELECT 2;", "b.sql", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "a.sql"), []byte(tc.first), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(root, tc.file), []byte(tc.second), 0o600))
			entry := sqlcSQLEntry{Engine: "postgresql", Queries: queryPaths{"."}}
			err := prepareQueries(root, []sqlcSQLEntry{entry})
			if tc.wantConflict {
				require.ErrorContains(t, err, "a.sql")
				require.ErrorContains(t, err, tc.file)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestOverlappingQuerySources(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "qa"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "qa", "a.sql"), []byte("-- name: Lookup :one\nSELECT 1;"), 0o600))
	entry := sqlcSQLEntry{Engine: "sqlite", Queries: queryPaths{"qa", "qa/*.sql"}}
	entries := []sqlcSQLEntry{entry}
	require.NoError(t, prepareQueries(root, entries))
	require.Equal(t, queryPaths{filepath.Join("qa", "a.sql")}, entries[0].Queries)
	entries[0].Gen.Go.Out = "storeA"
	other := entry
	other.Queries = queryPaths{"qa/*.sql"}
	other.Gen.Go.Out = "storeB"
	err := prepareQueries(root, []sqlcSQLEntry{entries[0], other})
	require.ErrorContains(t, err, "storeA")
	require.ErrorContains(t, err, "storeB")
	require.ErrorContains(t, err, "a.sql")
}

func TestSymlinkedQuerySource(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "query.sql")
	require.NoError(t, os.WriteFile(path, []byte("-- name: Lookup :one\nSELECT 1;"), 0o600))
	if err := os.Symlink(path, filepath.Join(root, "alias.sql")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	entries := []sqlcSQLEntry{{Engine: "sqlite", Queries: queryPaths{"query.sql", "alias.sql"}}}
	require.NoError(t, prepareQueries(root, entries))
	require.Equal(t, queryPaths{"query.sql"}, entries[0].Queries)
}
