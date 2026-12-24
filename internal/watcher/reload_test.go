package watcher

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen"
)

func reloadConfig(path string) string {
	return fmt.Sprintf(`version: "2"
schemas:
  - name: schema0
    engine: sqlite
    schema_dir: %s
    models: {output_dir: schema0, package_name: schema0, sql_package: database/sql}
`, path)
}

func TestWatchReload(t *testing.T) {
	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(data), 0o600))
	}
	for _, dir := range []string{"old", "next", "last"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0o700))
	}
	write("old/users.sql", "CREATE TABLE users(id INTEGER);")
	write("next/001.sql", "CREATE TABLE products(id INTEGER);")
	write("last/items.sql", "CREATE TABLE items(id INTEGER);")
	write("pgxgen.yaml", reloadConfig("old/users.sql"))
	log := startWatch(t, root, "old/users.sql")
	quiet := func() {
		t.Helper()
		select {
		case event := <-log.events:
			t.Fatalf("unexpected regeneration: %s", event)
		case <-time.After(2 * debounceDelay):
		}
	}

	write("pgxgen.yaml", reloadConfig("next"))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Product struct")
	write("old/users.sql", "CREATE TABLE ignored(id INTEGER);")
	write("other.yaml", reloadConfig("old/users.sql"))
	quiet()

	write("pgxgen.yaml", "version: [")
	log.wait(t, "reload config error:")
	write("next/002.sql", "CREATE TABLE accounts(id INTEGER);")
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Account struct")

	write("pgxgen.yaml", reloadConfig("last/items.sql")+"    tables: {missing: {}}\n")
	log.wait(t, "reload config error:")
	write("last/items.sql", "CREATE TABLE orders(id INTEGER);")
	quiet()
	write("next/003.sql", "CREATE TABLE posts(id INTEGER);")
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Post struct")

	write("pgxgen.yaml", "version: [")
	write(".swap", reloadConfig("last/items.sql"))
	require.NoError(t, os.Rename(filepath.Join(root, ".swap"), filepath.Join(root, "pgxgen.yaml")))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Order struct")
	write("next/004.sql", "CREATE TABLE ignored(id INTEGER);")
	quiet()
	write("last/items.sql", "CREATE TABLE companies(id INTEGER);")
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Company struct")
}

func TestReloadGeneratedSQLInSchemaDirectory(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "001.sql"), []byte("CREATE TABLE users(id INTEGER PRIMARY KEY);"), 0o600))
	path := filepath.Join(root, "pgxgen.yaml")
	require.NoError(t, os.WriteFile(path, []byte(reloadConfig(".")), 0o600))
	log := startWatch(t, root, ".")
	cfg := reloadConfig(".") + `    tables:
      users:
        queries_dir: .
        primary_column: id
        crud: {methods: {get: {}}}
`
	require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))
	log.wait(t, "regeneration complete")
	require.FileExists(t, filepath.Join(root, "users_gen.sql"))
	select {
	case event := <-log.events:
		t.Fatalf("generated file triggered watch: %s", event)
	case <-time.After(2 * debounceDelay):
	}
}

func TestWatchReloadSymlink(t *testing.T) {
	root := t.TempDir()
	configs := t.TempDir()
	first := filepath.Join(configs, "first.yaml")
	second := filepath.Join(configs, "second.yaml")
	link := filepath.Join(root, "pgxgen.yaml")
	for _, name := range []string{"users", "posts", "notes"} {
		sql := "CREATE TABLE " + name + "(id INTEGER);"
		require.NoError(t, os.WriteFile(filepath.Join(root, name+".sql"), []byte(sql), 0o600))
	}
	require.NoError(t, os.WriteFile(first, []byte(reloadConfig("users.sql")), 0o600))
	require.NoError(t, os.WriteFile(second, []byte("version: ["), 0o600))
	if err := os.Symlink(first, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	log := startWatch(t, root, "users.sql")
	require.NoError(t, os.WriteFile(first, []byte(reloadConfig("posts.sql")), 0o600))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Post struct")

	swap := filepath.Join(root, ".swap")
	require.NoError(t, os.Symlink(second, swap))
	require.NoError(t, os.Rename(swap, link))
	log.wait(t, "reload config error:")
	require.NoError(t, os.WriteFile(second, []byte(reloadConfig("notes.sql")), 0o600))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Note struct")
}

func TestWrittenSQL(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "users_gen.sql")
	deleted := filepath.Join(root, "obsolete.sql")
	require.NoError(t, os.WriteFile(file, []byte("generated"), 0o600))
	files := writtenSQL([]codegen.GenerationResult{
		{Path: file, Content: []byte("generated"), Action: codegen.ActionUpdate},
		{Path: deleted, Action: codegen.ActionDelete},
	})
	dir, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	changes := map[string]bool{filepath.Join(dir, "users_gen.sql"): true, filepath.Join(dir, "obsolete.sql"): true}
	latest := filepath.Join(dir, "users_gen.sql")
	require.Empty(t, files.trigger(latest, changes))
	changes["001.sql"] = true
	require.Equal(t, "001.sql", files.trigger(latest, changes))
	delete(changes, "001.sql")
	require.NoError(t, os.WriteFile(deleted, []byte("restored"), 0o600))
	require.Equal(t, filepath.Join(dir, "obsolete.sql"), files.trigger(latest, changes))
	delete(changes, filepath.Join(dir, "obsolete.sql"))
	require.NoError(t, os.WriteFile(file, []byte("hand edit"), 0o600))
	require.Equal(t, latest, files.trigger(latest, changes))
}

func TestSimultaneousLinkReload(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"users", "posts", "notes"} {
		sql := "CREATE TABLE " + name + "(id INTEGER);"
		require.NoError(t, os.WriteFile(filepath.Join(root, name+".sql"), []byte(sql), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.yaml"), []byte(reloadConfig("schema.sql")), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "b.yaml"), []byte(reloadConfig("notes.sql")), 0o600))
	link := filepath.Join(root, "schema.sql")
	config := filepath.Join(root, "pgxgen.yaml")
	if err := os.Symlink("users.sql", link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	require.NoError(t, os.Symlink("a.yaml", config))
	log := startWatch(t, root, "schema.sql")
	tempSchema, tempConfig := filepath.Join(root, ".schema"), filepath.Join(root, ".config")
	require.NoError(t, os.Symlink("posts.sql", tempSchema))
	require.NoError(t, os.Symlink("b.yaml", tempConfig))
	require.NoError(t, os.Rename(tempSchema, link))
	require.NoError(t, os.Rename(tempConfig, config))
	log.wait(t, "regeneration complete")
	require.Contains(t, readModels(t, root), "type Note struct")
	select {
	case event := <-log.events:
		t.Fatalf("unexpected second regeneration: %s", event)
	case <-time.After(2 * debounceDelay):
	}
}

func TestWatchConfigFilenameCase(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"users", "posts"} {
		sql := "CREATE TABLE " + name + "(id INTEGER);"
		require.NoError(t, os.WriteFile(filepath.Join(root, name+".sql"), []byte(sql), 0o600))
	}
	config, upper := filepath.Join(root, "pgxgen.yaml"), filepath.Join(root, "PGXGEN.YAML")
	write := func(path, schema string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(reloadConfig(schema)), 0o600))
	}
	write(config, "users.sql")
	_, err := os.Stat(upper)
	if os.IsNotExist(err) {
		write(upper, "users.sql")
		log := startWatchConfig(t, upper, "users.sql")
		write(config, "posts.sql")
		select {
		case event := <-log.events:
			t.Fatalf("unrelated config change: %s", event)
		case <-time.After(2 * debounceDelay):
		}
		config = upper
		write(config, "posts.sql")
		log.wait(t, "regeneration complete")
	} else {
		require.NoError(t, err)
		log := startWatchConfig(t, upper, "users.sql")
		write(config, "posts.sql")
		log.wait(t, "regeneration complete")
	}
	require.Contains(t, readModels(t, root), "type Post struct")
}

func TestWatchInvalidConfigLinkAndRemovedSchema(t *testing.T) {
	for _, tc := range []struct{ name, source, target, newSchema string }{
		{"file", "old/users.sql", "old/renamed.sql", "old/renamed.sql"},
		{"directory", "old", "renamed", "renamed/users.sql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, "old"), 0o700))
			file := func(name string) string { return filepath.Join(root, name) }
			write := func(name, content string) {
				t.Helper()
				require.NoError(t, os.WriteFile(file(name), []byte(content), 0o600))
			}
			write("old/users.sql", "CREATE TABLE users(id INTEGER);")
			write("a.yaml", reloadConfig("old/users.sql"))
			write("b.yaml", "version: [")
			if err := os.Symlink("a.yaml", file("pgxgen.yaml")); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
			log := startWatch(t, root, "old/users.sql")
			require.NoError(t, os.Symlink("b.yaml", file(".swap")))
			require.NoError(t, os.Rename(file(tc.source), file(tc.target)))
			require.NoError(t, os.Rename(file(".swap"), file("pgxgen.yaml")))
			log.wait(t, "reload config error:")
			deadline := time.After(3 * debounceDelay)
			for {
				select {
				case msg := <-log.events:
					require.NotContains(t, msg, "reload config error:")
					require.NotContains(t, msg, "cannot refresh schema watches")
				case <-deadline:
					write("b.yaml", reloadConfig(tc.newSchema))
					log.wait(t, "regeneration complete")
					require.Contains(t, readModels(t, root), "type User struct")
					return
				}
			}
		})
	}
}
