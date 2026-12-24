package watcher

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestWatchSchemaDirectoryReplacement(t *testing.T) {
	for _, kind := range []string{"symlink", "physical"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			p := &watchProject{t: t, root: t.TempDir()}
			current := p.path("current")
			p.write("next/s.sql", "CREATE TABLE accounts(id INTEGER);")
			if kind == "symlink" {
				p.write("old/s.sql", "CREATE TABLE users(id INTEGER);")
				require.NoError(t, os.Symlink("old", current))
			} else {
				p.write("current/s.sql", "CREATE TABLE users(id INTEGER);")
			}
			p.log = startWatch(t, p.root, "current")
			if kind == "symlink" {
				require.NoError(t, os.Symlink("next", p.path("swap")))
				require.NoError(t, os.Rename(p.path("swap"), current))
			} else {
				require.NoError(t, os.Rename(current, p.path("old")))
				require.NoError(t, os.Rename(p.path("next"), current))
			}
			p.wait()
			require.Contains(t, readModels(t, p.root), "type Account struct")
			p.write("old/s.sql", "CREATE TABLE ignored(id INTEGER);")
			p.quiet()
			p.write("current/s.sql", "CREATE TABLE posts(id INTEGER);")
			p.wait()
			require.Contains(t, readModels(t, p.root), "type Post struct")
		})
	}
}

func TestWatchRejectsCleanupSQLInMigrationDirectory(t *testing.T) {
	p := &watchProject{t: t, root: t.TempDir()}
	p.write("sql/s.sql", "CREATE TABLE users(id INTEGER PRIMARY KEY);")
	p.write("pgxgen.yaml", `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: sql
    defaults: {queries_dir: sql, crud: {auto_clean: true}}
    tables:
      users:
        primary_column: id
        crud: {methods: {get: {}}}
`)
	path := p.path("pgxgen.yaml")
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	err = Watch(ctx, logger.New(), cfg, path)
	require.ErrorContains(t, err, "auto_clean")
	require.ErrorContains(t, err, "schema_dir")
	require.NoFileExists(t, p.path("sql/users_gen.sql"))
	require.NoDirExists(t, p.path(".pgxgen"))
}

// A native rename event can invalidate the watch even when the original
// directory comes back under its old name between polls.
func TestWatchSchemaDirectoryRestored(t *testing.T) {
	p := &watchProject{t: t, root: t.TempDir()}
	p.write("current/s.sql", "CREATE TABLE users(id INTEGER);")
	inputs, err := resolveInputs(p.path("pgxgen.yaml"), watchConfig("current").Schemas)
	require.NoError(t, err)
	current, err := filepath.EvalSymlinks(p.path("current"))
	require.NoError(t, err)
	inputs.eventPath(fsnotify.Event{Name: current, Op: fsnotify.Rename})
	require.Equal(t, p.path("current"), inputs.changedPath())
}

func TestWatchStaggeredDirectoryReplacement(t *testing.T) {
	t.Parallel()
	p := &watchProject{t: t, root: t.TempDir()}
	p.write("one/s.sql", "CREATE TABLE users(id INTEGER);")
	p.write("two/s.sql", "CREATE TABLE notes(id INTEGER);")
	p.write("nextone/s.sql", "CREATE TABLE posts(id INTEGER);")
	p.write("nexttwo/s.sql", "CREATE TABLE products(id INTEGER);")
	p.log = startWatch(t, p.root, "one", "two")
	require.NoError(t, os.Rename(p.path("one"), p.path("retired1")))
	require.NoError(t, os.Rename(p.path("two"), p.path("retired2")))
	require.NoError(t, os.Rename(p.path("nextone"), p.path("one")))
	p.log.wait(t, "generate error:")
	p.quiet()
	require.NoError(t, os.Rename(p.path("nexttwo"), p.path("two")))
	p.wait()
	require.Contains(t, readModels(t, p.root), "type Post struct")
	require.Contains(t, p.read("schema1/models.go"), "type Product struct")
	p.write("two/s.sql", "CREATE TABLE orders(id INTEGER);")
	p.wait()
	require.Contains(t, p.read("schema1/models.go"), "type Order struct")
}
