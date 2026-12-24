package watcher

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

type watchLog struct {
	logger.Logger
	events chan string
}

func (l *watchLog) Info(args ...any)                 { l.events <- fmt.Sprint(args...) }
func (l *watchLog) Infof(format string, args ...any) { l.events <- fmt.Sprintf(format, args...) }

func (l *watchLog) wait(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for {
		select {
		case event := <-l.events:
			t.Log(event)
			if strings.Contains(event, want) {
				return
			}
			if strings.Contains(event, "error:") {
				t.Fatal(event)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q", want)
		}
	}
}

func watchConfig(paths ...string) *config.V2Config {
	cfg := &config.V2Config{Version: "2"}
	for i, path := range paths {
		name := fmt.Sprintf("schema%d", i)
		cfg.Schemas = append(cfg.Schemas, config.SchemaConfig{
			Name: name, Engine: "sqlite", SchemaDir: path,
			Models: &config.ModelsConfig{OutputDir: name, PackageName: name, SqlPackage: "database/sql"},
		})
	}
	return cfg
}

func startWatch(t *testing.T, root string, paths ...string) *watchLog {
	t.Helper()
	return startWatchConfig(t, filepath.Join(root, "pgxgen.yaml"), paths...)
}

func startWatchConfig(t *testing.T, path string, paths ...string) *watchLog {
	t.Helper()
	return startLoadedWatch(t, path, watchConfig(paths...))
}

func startLoadedWatch(t *testing.T, path string, cfg *config.V2Config) *watchLog {
	t.Helper()
	log := &watchLog{Logger: logger.New(), events: make(chan string, 100)}
	startLoggedWatch(t, path, cfg, log)
	log.wait(t, "watching for changes")
	return log
}

func startLoggedWatch(t *testing.T, path string, cfg *config.V2Config, log logger.Logger) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Watch(ctx, log, cfg, path) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(3 * time.Second):
			t.Error("watch did not stop")
		}
	})
}

func readModels(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "schema0", "models.go"))
	require.NoError(t, err)
	return string(data)
}

func TestWatchFile(t *testing.T) {
	dir := t.TempDir()
	schema := filepath.Join(dir, "schema.sql")
	require.NoError(t, os.WriteFile(schema, []byte("CREATE TABLE users(id INTEGER);"), 0o600))
	log := startWatch(t, dir, "./migrations/../schema.sql")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sibling.sql"), []byte("SELECT 1;"), 0o600))
	select {
	case event := <-log.events:
		t.Fatalf("unrelated event: %s", event)
	case <-time.After(2 * debounceDelay):
	}
	require.NoDirExists(t, filepath.Join(dir, "schema0"))

	require.NoError(t, os.WriteFile(schema, []byte("CREATE TABLE accounts(id INTEGER);"), 0o600))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, dir), "type Account struct")

	stage := filepath.Join(dir, ".swap")
	require.NoError(t, os.WriteFile(stage, []byte("CREATE TABLE posts(id INTEGER);"), 0o600))
	require.NoError(t, os.Rename(stage, schema))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, dir), "type Post struct")

	require.NoError(t, os.WriteFile(schema, []byte("CREATE TABLE products(id INTEGER);"), 0o600))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, dir), "type Product struct")
}

func TestWatchDirectory(t *testing.T) {
	dir := t.TempDir()
	migrations := filepath.Join(dir, "sql")
	require.NoError(t, os.Mkdir(migrations, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(migrations, "001.sql"), []byte("CREATE TABLE users(id INTEGER);"), 0o600))
	log := startWatch(t, dir, "sql", migrations)
	sql := filepath.Join(migrations, "002.SQL")
	require.NoError(t, os.WriteFile(sql, []byte("CREATE TABLE accounts(id INTEGER);"), 0o600))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, dir), "type Account struct")
	require.FileExists(t, filepath.Join(dir, "schema1", "models.go"))

	require.NoError(t, os.WriteFile(sql, []byte("CREATE TABLE posts(id INTEGER);"), 0o600))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, dir), "type Post struct")

	hidden := filepath.Join(migrations, "002.ignore")
	require.NoError(t, os.Rename(sql, hidden))
	log.wait(t, "regeneration complete")
	require.NotContains(t, readModels(t, dir), "type Post struct")

	require.NoError(t, os.Rename(hidden, sql))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, dir), "type Post struct")

	require.NoError(t, os.Remove(sql))
	log.wait(t, "regeneration complete")
	require.NotContains(t, readModels(t, dir), "type Post struct")
}

func TestWatchInvalidSource(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte("CREATE TABLE t(id INT);"), 0o600))
	for _, tc := range []struct {
		paths []string
		want  string
	}{
		{nil, "schema"},
		{[]string{""}, "schema_dir"},
		{[]string{"missing.sql"}, "missing.sql"},
		{[]string{"schema.sql", "missing.sql"}, "missing.sql"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		err := Watch(ctx, logger.New(), watchConfig(tc.paths...), filepath.Join(dir, "pgxgen.yaml"))
		cancel()
		require.ErrorContains(t, err, tc.want)
	}
}

func TestWatchInputs(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "schema.ddl")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	config := filepath.Join(root, "pgxgen.yaml")
	inputs, err := resolveInputs(config, watchConfig(".", root, file, "./schema.ddl").Schemas)
	require.NoError(t, err)
	require.Len(t, inputs, 1)
	dir, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		op   fsnotify.Op
		want bool
	}{
		{"schema.ddl", fsnotify.Write, true},
		{"other.ddl", fsnotify.Write, false},
		{"new.SQL", fsnotify.Create, true},
		{"old.sql", fsnotify.Remove, true},
		{"old.sql", fsnotify.Rename, true},
		{"old.sql", fsnotify.Chmod, false},
		{"old.Down.SQL", fsnotify.Write, false},
		{"nested/other.sql", fsnotify.Write, false},
	} {
		event := fsnotify.Event{Name: filepath.Join(dir, tc.name), Op: tc.op}
		require.Equal(t, tc.want, inputs.eventPath(event) != "", event.String())
	}
}

func TestWatchFileSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target.sql")
	link := filepath.Join(dir, "schema.sql")
	require.NoError(t, os.WriteFile(target, nil, 0o600))
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	inputs, err := resolveInputs(filepath.Join(dir, "pgxgen.yaml"), watchConfig("schema.sql").Schemas)
	require.NoError(t, err)
	require.Len(t, inputs, 2)
	for _, path := range []string{target, link} {
		parent, err := filepath.EvalSymlinks(filepath.Dir(path))
		require.NoError(t, err)
		require.NotEmpty(t, inputs.eventPath(fsnotify.Event{Name: filepath.Join(parent, filepath.Base(path)), Op: fsnotify.Create}))
		require.Empty(t, inputs.eventPath(fsnotify.Event{Name: filepath.Join(parent, "other.sql"), Op: fsnotify.Create}))
	}
}

func TestWatchReplaceSymlink(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(t.TempDir(), "a.sql")
	second := filepath.Join(t.TempDir(), "b.sql")
	link := filepath.Join(root, "schema.sql")
	swap := filepath.Join(root, ".swap")
	write := func(path, table string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte("CREATE TABLE "+table+"(id INTEGER);"), 0o600))
	}
	write(first, "users")
	write(second, "accounts")
	if err := os.Symlink(first, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	log := startWatch(t, root, "schema.sql")
	require.NoError(t, os.Symlink(second, swap))
	require.NoError(t, os.Rename(swap, link))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Account struct")
	write(first, "ignored")
	select {
	case event := <-log.events:
		t.Fatalf("old target event: %s", event)
	case <-time.After(2 * debounceDelay):
	}
	write(second, "posts")
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Post struct")

	write(swap, "products")
	require.NoError(t, os.Rename(swap, link))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Product struct")
	write(first, "ignored")
	write(second, "ignored")
	select {
	case event := <-log.events:
		t.Fatalf("stale target event: %s", event)
	case <-time.After(2 * debounceDelay):
	}
}

func TestFailedReplacementKeepsWatches(t *testing.T) {
	root := t.TempDir()
	inputs, err := resolveInputs(filepath.Join(root, "pgxgen.yaml"), watchConfig(".").Schemas)
	require.NoError(t, err)
	var w registrations
	require.NoError(t, w.replace(inputs))
	defer func() { _ = w.Close() }()
	prev := w.Watcher
	bad := watchInputs{filepath.Join(root, "missing"): {}}
	require.ErrorContains(t, w.replace(bad), "missing")
	require.Same(t, prev, w.Watcher)
	require.Equal(t, inputs, w.inputs)
	require.Len(t, w.WatchList(), 1)
}
