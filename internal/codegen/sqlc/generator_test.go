package sqlc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestSQLCWorkerArguments(t *testing.T) {
	path := filepath.Join("example", ".pgxgen", "sqlc-run-0123456789.yaml")
	require.True(t, isSQLCWorker([]string{workerName, workerFlag, path}))
	for _, args := range [][]string{
		{"pgxgen", workerFlag, path},
		{workerName, "generate", path},
		{workerName, workerFlag},
		{workerName, workerFlag, path, "--help"},
		{workerName, workerFlag, "sqlc-run-0123456789.yaml"},
		{workerName, workerFlag, filepath.Join(".pgxgen", "sqlc.yaml")},
	} {
		require.False(t, isSQLCWorker(args))
	}
}

func TestSQLCCancellation(t *testing.T) {
	root, schema := sqlcProject(t, "id")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g := NewGenerator(logger.New(), root)
	g.invoke = func(ctx context.Context, path string) error {
		require.FileExists(t, path)
		cancel()
		return runSQLC(ctx, path)
	}
	err := g.RunContext(ctx, schema)
	require.ErrorIs(t, err, context.Canceled)
	require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
	require.NoDirExists(t, filepath.Join(root, "store"))
}

func TestSQLCSnapshotSymlink(t *testing.T) {
	root, schema := sqlcProject(t, "id")
	schema.Sqlc.KeepGeneratedConfig = true
	g := NewGenerator(logger.New(), root)
	require.NoError(t, g.Run(schema))
	dir := filepath.Join(root, ".pgxgen")
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	path := filepath.Join(dir, files[0].Name())
	other := filepath.Join(root, "saved")
	require.NoError(t, os.Rename(path, other))
	if err := os.Symlink(other, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.ErrorContains(t, g.Run(schema), path)
	target, err := os.Readlink(path)
	require.NoError(t, err)
	require.Equal(t, other, target)
}

func TestSQLCIndependentTemporaryConfigs(t *testing.T) {
	root, schema := sqlcProject(t, "id")
	first, second := NewGenerator(logger.New(), root), NewGenerator(logger.New(), root)
	first.invoke = func(ctx context.Context, firstPath string) error {
		before, err := os.ReadFile(firstPath)
		require.NoError(t, err)
		second.invoke = func(_ context.Context, secondPath string) error {
			require.NotEqual(t, firstPath, secondPath)
			require.Equal(t, filepath.Dir(firstPath), filepath.Dir(secondPath))
			require.FileExists(t, firstPath)
			require.FileExists(t, secondPath)
			return os.ErrInvalid
		}
		require.ErrorIs(t, second.RunContext(ctx, schema), os.ErrInvalid)
		after, err := os.ReadFile(firstPath)
		require.NoError(t, err)
		require.Equal(t, before, after)
		files, err := os.ReadDir(filepath.Dir(firstPath))
		require.NoError(t, err)
		require.Len(t, files, 2) // only the first worker's config and private migration directory
		require.Equal(t, filepath.Base(firstPath), files[0].Name())
		require.True(t, files[1].IsDir())
		return os.ErrPermission
	}
	require.ErrorIs(t, first.RunContext(t.Context(), schema), os.ErrPermission)
	require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
}

func TestSQLCSnapshotOnError(t *testing.T) {
	root, schema := sqlcProject(t, "missing")
	g := NewGenerator(logger.New(), root)
	var exit *exec.ExitError
	require.ErrorAs(t, g.RunContext(t.Context(), schema), &exit)
	dir := filepath.Join(root, ".pgxgen")
	require.NoDirExists(t, dir)
	schema.Sqlc.KeepGeneratedConfig = true
	require.ErrorAs(t, g.RunContext(t.Context(), schema), &exit)
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Contains(t, files[0].Name(), "sqlc-main-")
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

func TestSQLCSnapshotDoesNotAliasActiveConfig(t *testing.T) {
	root, schema := sqlcProject(t, "id")
	schema.Sqlc.KeepGeneratedConfig = true
	g := NewGenerator(logger.New(), root)
	g.invoke = func(ctx context.Context, path string) error {
		before, err := os.ReadFile(path)
		require.NoError(t, err)
		snapshots, err := filepath.Glob(filepath.Join(filepath.Dir(path), "sqlc-main-*.yaml"))
		require.NoError(t, err)
		require.Len(t, snapshots, 1)
		snapshot := snapshots[0]
		saved, err := os.ReadFile(snapshot)
		require.NoError(t, err)
		require.Equal(t, snapshotName(schema.Name, saved), filepath.Base(snapshot))
		require.NotContains(t, string(saved), "stage-")
		require.Contains(t, string(before), "stage-")
		require.NoError(t, os.WriteFile(snapshot, []byte("edited"), 0o600))
		after, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, string(before), string(after))
		return runSQLC(ctx, path)
	}
	require.NoError(t, g.RunContext(t.Context(), schema))
	require.FileExists(t, filepath.Join(root, "store", "list.sql.go"))
}

func TestSharedPackageWorkerInvocations(t *testing.T) {
	root, schema := sqlcProject(t, "id")
	schema.Tables["orders"] = config.TableConfig{QueriesDir: "sales"}
	require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte("CREATE TABLE users (id INTEGER PRIMARY KEY); CREATE TABLE orders (id INTEGER PRIMARY KEY);"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "sales"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "sales", "orders.sql"), []byte("-- name: ListOrders :many\nSELECT * FROM orders;"), 0o600))

	g := NewGenerator(logger.New(), root)
	invoke := g.invoke
	calls := 0
	g.invoke = func(ctx context.Context, path string) error {
		calls++
		return invoke(ctx, path)
	}
	prepared, err := Prepare(root, schema)
	require.NoError(t, err)
	require.Len(t, prepared.cfg.SQL, 1)
	require.Len(t, prepared.cfg.SQL[0].Queries, 2)
	require.Zero(t, calls)
	files, err := g.Render(t.Context(), prepared, nil)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.NotEmpty(t, files)
	require.NoDirExists(t, filepath.Join(root, "store"))
}

func TestQueryFilenames(t *testing.T) {
	for _, tc := range []struct{ name, first, second, problem string }{
		{"ignored", "_list.sql", "other.sql", "Go ignores"},
		{"case collision", "users.sql", "Users.sql", "differ only in case"},
		{"unicode collision", "site.sql", "ſite.sql", "differ only in case"},
		{"same spelling", "list.sql", "list.sql", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, s := sqlcProject(t, "id")
			if tc.first != "list.sql" {
				require.NoError(t, os.Rename(filepath.Join(root, "queries", "list.sql"), filepath.Join(root, "queries", tc.first)))
			}
			s.Tables["orders"] = config.TableConfig{QueriesDir: "more"}
			require.NoError(t, os.Mkdir(filepath.Join(root, "more"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(root, "more", tc.second), []byte("-- name: Other :one\nSELECT 1;"), 0o600))

			prepared, err := Prepare(root, s)
			require.NoError(t, err)
			err = prepared.SelectQueries(t.Context(), root, nil, nil, nil, nil)
			called := false
			g := NewGenerator(logger.New(), root)
			g.invoke = func(context.Context, string) error {
				called = true
				return nil
			}
			standaloneErr := g.Run(s)
			if tc.problem == "" {
				require.NoError(t, err)
				require.NoError(t, standaloneErr)
				require.True(t, called)
				return
			}
			for _, problem := range []error{err, standaloneErr} {
				require.ErrorContains(t, problem, tc.problem)
				require.ErrorContains(t, problem, tc.first)
				if tc.first != "_list.sql" {
					require.ErrorContains(t, problem, tc.second)
				}
			}
			require.False(t, called)
		})
	}
}
