package watcher

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

type watchProject struct {
	t    *testing.T
	root string
	log  *watchLog
}

const sourceConfig = `version: "2"
templates: {crud_dir: overrides}
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: queries, output_dir: store}
    sqlc: {defaults: {sql_package: database/sql, emit_interface: true}}
    tables:
      users:
        primary_column: id
        crud: {methods: {get: {}}}
`

func sourceProject(t *testing.T, body string) *watchProject {
	t.Helper()
	p := &watchProject{t: t, root: t.TempDir()}
	p.write("schema.sql", "CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT NOT NULL);")
	p.write("pgxgen.yaml", body)
	cfg, err := config.LoadV2Config(p.path("pgxgen.yaml"))
	require.NoError(t, err)
	p.log = startLoadedWatch(t, p.path("pgxgen.yaml"), cfg)
	return p
}

func (p *watchProject) path(file string) string { return filepath.Join(p.root, file) }

func (p *watchProject) write(file, content string) {
	p.t.Helper()
	path := p.path(file)
	require.NoError(p.t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(p.t, os.WriteFile(path, []byte(content), 0o600))
}

func (p *watchProject) read(file string) string {
	p.t.Helper()
	b, err := os.ReadFile(p.path(file))
	require.NoError(p.t, err)
	return string(b)
}

func (p *watchProject) wait() {
	p.t.Helper()
	p.log.wait(p.t, "regeneration complete")
}

func (p *watchProject) quiet() {
	p.t.Helper()
	select {
	case event := <-p.log.events:
		p.t.Fatalf("unexpected watcher activity: %s", event)
	case <-time.After(3 * debounceDelay):
	}
}

const overridePath = "overrides/sqlite/get.sql.tmpl"

func TestWatchTemplateOverrides(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, sourceConfig)
	const tmpl = "-- name: {{ .MethodName }} :one\nSELECT name FROM users WHERE id=?;"
	p.write(overridePath, tmpl)
	p.wait()
	require.Contains(t, p.read("queries/users_gen.sql"), "SELECT name")
	require.Contains(t, p.read("store/users_gen.sql.go"), "SELECT name")
	p.write(overridePath, "{{")
	p.log.wait(t, "generate error:")
	p.write(".swap", tmpl+"\n-- restored")
	require.NoError(t, os.Rename(p.path(".swap"), p.path(overridePath)))
	p.wait()
	require.Contains(t, p.read("queries/users_gen.sql"), "-- restored")
	require.NoError(t, os.Remove(p.path(overridePath)))
	p.wait()
	require.Contains(t, p.read("queries/users_gen.sql"), "SELECT *")
	p.write("overrides/sqlite/create.sql.tmpl", "ignored")
	p.write("overrides/mysql/get.sql.tmpl", "ignored")
	p.quiet()
}

func TestWatchHandwrittenNeighbors(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, sourceConfig)
	const manual = "queries/manual_gen.sql"
	p.write(manual, "-- name: ListNames :many\nSELECT name FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "ListNames(")
	require.Contains(t, p.read("store/querier.go"), "GetUser(")
	p.write("queries/.swap", "-- name: ReadNames :many\nSELECT name FROM users;")
	require.NoError(t, os.Rename(p.path("queries/.swap"), p.path(manual)))
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "ReadNames(")
	p.write("queries/ignored.down.sql", "garbage")
	p.write("queries/ignored.SQL", "garbage")
	p.write("queries/.ignore.sql", "garbage")
	p.write("queries/x.go", "package queries")
	p.quiet()
	require.NoError(t, os.Remove(p.path(manual)))
	p.wait()
	require.NotContains(t, p.read("store/querier.go"), "ReadNames(")
	p.quiet()
}

func TestWatchSharedSourceReload(t *testing.T) {
	t.Parallel()
	const config = `version: "2"
templates: {crud_dir: shared}
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: shared/sqlite, output_dir: store, crud: {auto_clean: true}}
    sqlc:
      keep_generated_config: true
      defaults: {sql_package: database/sql, emit_interface: true}
    tables:
      users:
        primary_column: id
        crud: {methods: {get: {}}}
`
	p := sourceProject(t, config)
	p.write("shared/sqlite/a.sql", "-- name: Read :many\nSELECT * FROM users;")
	p.write("shared/sqlite/get.sql.tmpl", "-- name: Custom :one\nSELECT * FROM users LIMIT 1;")
	p.write("shared/sqlite/a.sql", "-- name: Latest :many\nSELECT * FROM users;")
	p.wait()
	out := p.read("store/querier.go")
	require.Contains(t, out, "Custom(")
	require.Contains(t, out, "Latest(")
	p.quiet()

	p.write("pgxgen.yaml", "version: [")
	p.log.wait(t, "reload config error:")
	p.write("shared/sqlite/a.sql", "-- name: AfterError :many\nSELECT * FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "AfterError(")

	p.write(".next", sourceConfig)
	require.NoError(t, os.Rename(p.path(".next"), p.path("pgxgen.yaml")))
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "GetUser(")
	p.write("shared/sqlite/a.sql", "broken")
	p.write("shared/sqlite/get.sql.tmpl", "broken")
	p.quiet()
	p.write("queries/next.sql", "-- name: Next :many\nSELECT * FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Next(")
}

func TestWatchRetargetedTemplate(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, `version: "2"
templates: {crud_dir: overrides}
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: queries}
    tables:
      users:
        primary_column: id
        soft_delete: {column: name}
        crud: {methods: {delete: {}}}
`)
	p.write("templates/one", "SELECT 1;")
	p.write("templates/two", "SELECT 2;")
	p.write("overrides/sqlite/delete.sql.tmpl", "unused")
	link := p.path("overrides/sqlite/soft_delete.sql.tmpl")
	if err := os.Symlink(p.path("templates/one"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	p.wait()
	require.Contains(t, p.read("queries/users_gen.sql"), "SELECT 1")
	p.write("templates/one", "SELECT 3;")
	p.wait()
	require.Contains(t, p.read("queries/users_gen.sql"), "SELECT 3")
	require.NoError(t, os.Symlink(p.path("templates/two"), p.path(".link")))
	require.NoError(t, os.Rename(p.path(".link"), link))
	p.wait()
	require.Contains(t, p.read("queries/users_gen.sql"), "SELECT 2")
	p.write("templates/one", "SELECT 4;")
	p.quiet()
	require.NoError(t, os.Rename(p.path("overrides"), p.path("old")))
	p.wait()
	require.Contains(t, p.read("queries/users_gen.sql"), "UPDATE users")
	p.write("overrides/sqlite/soft_delete.sql.tmpl", "SELECT 5;")
	p.wait()
	require.Contains(t, p.read("queries/users_gen.sql"), "SELECT 5")
}

func TestWatchQueryGlob(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    sqlc: {defaults: {sql_package: database/sql, emit_interface: true}}
    tables:
      users: {queries_dir: "queries/*/*.sql", output_dir: store}
    custom_queries:
      - {name: Base, output_dir: queries/first, type: many, sql: SELECT id FROM users;}
`)
	p.write("queries/two/read.sql", "-- name: Additional :many\nSELECT name FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Additional(")
	p.write("queries/skipped.sql", "garbage")
	p.write("queries/two/ignored.down.sql", "garbage")
	p.quiet()
	require.NoError(t, os.Rename(p.path("queries/two"), p.path("moved")))
	p.wait()
	require.NotContains(t, p.read("store/querier.go"), "Additional(")
	if err := os.Symlink(p.path("moved"), p.path("queries/link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Additional(")
	p.write("moved/read.sql", "-- name: ViaLink :many\nSELECT name FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "ViaLink(")
}

func TestWatchInPlaceSourceEdit(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, sourceConfig)
	const query = "queries/manual.sql"
	p.write(query, "-- name: Old :many\nSELECT * FROM users;")
	p.wait()
	p.quiet()
	old, err := os.Stat(p.path(query))
	require.NoError(t, err)
	p.write(query, "-- name: New :many\nSELECT * FROM users;")
	require.NoError(t, os.Chtimes(p.path(query), old.ModTime(), old.ModTime()))
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "New(")
}

func TestWatchSymlinkSourceEdit(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, sourceConfig)
	const query = "outside/read.sql"
	p.write(query, "-- name: Old :many\nSELECT * FROM users;")
	require.NoError(t, os.Mkdir(p.path("queries"), 0o700))
	if err := os.Symlink(p.path(query), p.path("queries/read.sql")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	p.wait()
	p.quiet()
	old, err := os.Stat(p.path(query))
	require.NoError(t, err)
	p.write(query, "-- name: New :many\nSELECT * FROM users;")
	require.NoError(t, os.Chtimes(p.path(query), old.ModTime(), old.ModTime()))
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "New(")
}

type sqlcPause struct {
	*watchLog
	resume <-chan struct{}
}

func (l sqlcPause) Infof(format string, args ...any) {
	l.watchLog.Infof(format, args...)
	if strings.Contains(fmt.Sprintf(format, args...), "stage: sqlc") {
		<-l.resume
	}
}

func TestWatchSourceDuringGeneration(t *testing.T) {
	t.Parallel()
	p := &watchProject{t: t, root: t.TempDir(), log: &watchLog{Logger: logger.New(), events: make(chan string, 100)}}
	p.write("schema.sql", "CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT NOT NULL);")
	p.write("pgxgen.yaml", sourceConfig)
	path := p.path("pgxgen.yaml")
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	resume := make(chan struct{})
	startLoggedWatch(t, path, cfg, sqlcPause{p.log, resume})
	// Release the worker on assertion failure too.
	t.Cleanup(func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	})
	p.log.wait(t, "watching for changes")
	p.write("queries/read.sql", "-- name: Read :many\nSELECT * FROM users;")
	p.log.wait(t, "stage: sqlc")
	// CRUD already rendered, so the next run must see the new template.
	p.write(overridePath, "{{")
	p.write(overridePath, "-- name: Latest :one\nSELECT name FROM users WHERE id=?;")
	close(resume)
	p.wait()
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Latest(")
	p.quiet()
}

func TestWatchImplicitQueries(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: manual, output_dir: store}
    sqlc: {defaults: {sql_package: database/sql, emit_interface: true}}
    custom_queries:
      - {name: Base, output_dir: generated, type: many, sql: SELECT id FROM users;}
`)
	p.write("manual/read.sql", "-- name: Read :many\nSELECT name FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Read(")
	require.Contains(t, p.read("store/querier.go"), "Base(")
	p.write("generated/neighbor.sql", "ignored")
	p.quiet()
	require.NoError(t, os.Remove(p.path("manual/read.sql")))
	p.wait()
	require.NotContains(t, p.read("store/querier.go"), "Read(")
}

func TestWatchPackageQueries(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, sourceConfig)
	p.write("input/one.sql", "-- name: First :many\nSELECT id FROM users;")
	p.write("input/team/read.sql", "-- name: Second :many\nSELECT name FROM users;")
	p.write("pgxgen.yaml", `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: ignored, output_dir: elsewhere}
    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
      packages:
        - {queries: [input/one.sql, "input/*/read.sql"], output_dir: store}
`)
	p.wait()
	p.write("input/other.sql", "ignored")
	p.write("ignored/file.sql", "ignored")
	p.quiet()
	p.write("input/one.sql", "-- name: Updated :many\nSELECT name FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Updated(")
	p.write("input/team/read.sql", "-- name: Changed :many\nSELECT id FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Changed(")
	require.NoError(t, os.Remove(p.path("input/one.sql")))
	p.log.wait(t, "generate error:")
	p.write("input/one.sql", "-- name: Fixed :many\nSELECT id FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Fixed(")
}

func TestWatchQueryAliases(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, sourceConfig)
	p.write("outside/read.sql", "-- name: Read :many\nSELECT name FROM users;")
	require.NoError(t, os.Mkdir(p.path("manual"), 0o700))
	for _, name := range []string{"first.sql", "second.sql"} {
		if err := os.Symlink(p.path("outside/read.sql"), p.path("manual/"+name)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	p.write("pgxgen.yaml", `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {crud: {auto_clean: true}}
    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
      packages: [{queries: [manual], output_dir: store}]
`)
	p.wait()
	require.FileExists(t, p.path("store/first.sql.go"))
	require.NoError(t, os.Remove(p.path("manual/first.sql")))
	p.wait()
	require.FileExists(t, p.path("store/second.sql.go"))
	require.NoFileExists(t, p.path("store/first.sql.go"))
	p.quiet()
}

func TestWatchCaseAliasWrites(t *testing.T) {
	t.Parallel()
	const body = `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: QUERIES, output_dir: store, crud: {auto_clean: true}}
    sqlc: {defaults: {sql_package: database/sql, emit_interface: true}}
    custom_queries:
      - {name: Base, output_dir: queries, type: many, sql: SELECT id FROM users;}
`
	p := sourceProject(t, body)
	p.write("queries/manual.sql", "-- name: Read :many\nSELECT name FROM users;")
	if _, err := os.Stat(p.path("QUERIES/manual.sql")); os.IsNotExist(err) {
		p.quiet()
		return
	}
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Read(")
	p.quiet()
	base, _, _ := strings.Cut(body, "    custom_queries:")
	p.write("pgxgen.yaml", base)
	p.wait()
	require.NoFileExists(t, p.path("queries/custom_base_gen.sql"))
	p.quiet()
}

func TestWatchInitiallyEmptyDefaults(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: manual, output_dir: store, crud: {auto_clean: true}}
    sqlc: {defaults: {sql_package: database/sql, emit_interface: true}}
`)
	p.write("manual/read.sql", "-- name: First :many\nSELECT name FROM users;")
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "First(")
	require.NoError(t, os.Remove(p.path("manual/read.sql")))
	p.wait()
	require.NoFileExists(t, p.path("store/querier.go"))
	p.quiet()
}

func TestWatchExplicitQueryCase(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, sourceConfig)
	p.write("input/read.sql", "-- name: First :many\nSELECT name FROM users;")
	upper := p.path("input/READ.sql")
	if _, err := os.Stat(upper); os.IsNotExist(err) {
		p.write("input/READ.sql", "-- name: First :many\nSELECT name FROM users;")
	}
	p.write("pgxgen.yaml", `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
      packages: [{queries: [input/READ.sql], output_dir: store}]
`)
	p.wait()
	lower := p.path("input/read.sql")
	info, err := os.Stat(lower)
	require.NoError(t, err)
	p.write("input/read.sql", "-- name: Other :many\nSELECT name FROM users;")
	require.NoError(t, os.Chtimes(lower, info.ModTime(), info.ModTime()))
	if !sameEntry(upper, lower) {
		p.quiet()
		return
	}
	p.wait()
	require.Contains(t, p.read("store/querier.go"), "Other(")
}

func TestWatchReplacedSharedDirectory(t *testing.T) {
	for _, schemaDir := range []string{"overrides/sqlite/schema.sql", "overrides/sqlite"} {
		t.Run(schemaDir, func(t *testing.T) {
			t.Parallel()
			p := &watchProject{t: t, root: t.TempDir()}
			const schema = "CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT NOT NULL);"
			p.write("overrides/sqlite/schema.sql", schema)
			p.write(overridePath, "SELECT 1;")
			p.write("pgxgen.yaml", `version: "2"
templates: {crud_dir: overrides}
schemas:
  - name: main
    engine: sqlite
    schema_dir: `+schemaDir+`
    defaults: {queries_dir: queries}
    tables:
      users:
        primary_column: id
        crud: {methods: {get: {}}}
`)
			cfg, err := config.LoadV2Config(p.path("pgxgen.yaml"))
			require.NoError(t, err)
			p.log = startLoadedWatch(t, p.path("pgxgen.yaml"), cfg)
			p.write("next/schema.sql", schema)
			p.write("next/get.sql.tmpl", "SELECT 2;")
			require.NoError(t, os.Rename(p.path("overrides/sqlite"), p.path("old")))
			require.NoError(t, os.Rename(p.path("next"), p.path("overrides/sqlite")))
			p.wait()
			require.Contains(t, p.read("queries/users_gen.sql"), "SELECT 2;")
			p.write(overridePath, "SELECT 3;")
			p.wait()
			require.Contains(t, p.read("queries/users_gen.sql"), "SELECT 3;")
			p.write("overrides/sqlite/schema.sql", "CREATE TABLE posts(id INTEGER PRIMARY KEY);")
			p.log.wait(t, "generate error:")
			p.write("overrides/sqlite/schema.sql", schema)
			p.wait()
		})
	}
}

func TestWatchNewAliasOfOutput(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, sourceConfig)
	p.write("queries/manual.sql", "-- name: Other :many\nSELECT name FROM users;")
	p.wait()
	p.quiet()
	if err := os.Symlink("users_gen.sql", p.path("queries/a.sql")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	p.wait()
	require.Contains(t, p.read("store/a.sql.go"), "GetUser(")
	p.quiet()
}

func TestWatchQueryDirectoryAliases(t *testing.T) {
	t.Parallel()
	p := sourceProject(t, sourceConfig)
	p.write("alt/one/other.sql", "-- name: Other :many\nSELECT name FROM users;")
	p.write("pgxgen.yaml", strings.Replace(sourceConfig, "    sqlc: {defaults: {sql_package: database/sql, emit_interface: true}}", `    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
      packages: [{queries: ['alt/*/*.sql'], output_dir: second}]`, 1))
	p.wait()
	p.quiet()
	link := p.path("alt/extra")
	if err := os.Symlink("../queries", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	p.log.wait(t, "conflicting destinations")
	require.NoError(t, os.Symlink("one", p.path("alt/.next")))
	require.NoError(t, os.Rename(p.path("alt/.next"), link))
	p.wait()
	require.NoError(t, os.Symlink("../queries", p.path("alt/.next")))
	require.NoError(t, os.Rename(p.path("alt/.next"), link))
	p.log.wait(t, "conflicting destinations")
	require.NoError(t, os.Remove(link))
	p.wait()
	p.quiet()
}
