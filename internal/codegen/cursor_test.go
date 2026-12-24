package codegen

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

func TestCursorClient(t *testing.T) {
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			root := t.TempDir()
			write := func(name, content string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0o600))
			}
			write("go.mod", "module example.org/feed\n\ngo 1.27.0\n")
			cursorType := "TIMESTAMP"
			if engine == "sqlite" {
				cursorType = "TEXT"
			}
			write("schema.sql", fmt.Sprintf(`CREATE TABLE items (
				shard INTEGER NOT NULL, id BIGINT NOT NULL,
				created_at %s NOT NULL, deleted_at TIMESTAMP NULL,
				score INTEGER NOT NULL, PRIMARY KEY (shard, id));`, cursorType))
			manual := "?"
			args := "arg.Shard, arg.Score, arg.CreatedAt, arg.CreatedAt_2, arg.Shard_2, arg.Shard_3, arg.ID, arg.Limit"
			if engine == "postgresql" {
				manual = "$1"
				args = "arg.Score, arg.Shard, arg.CreatedAt, arg.Shard_2, arg.ID, arg.Limit"
			}
			write("pgxgen.yaml", fmt.Sprintf(`version: "2"
schemas:
  - name: main
    engine: %s
    schema_dir: schema.sql
    sqlc: {defaults: {sql_package: database/sql}}
    defaults:
      queries_dir: q
      output_dir: store
      crud:
        methods:
          find:
            cursor: {columns: [created_at, shard, id], direction: ASC}
    tables:
      items:
        soft_delete: {column: deleted_at}
        crud:
          methods:
            find:
              name: Page
              where: {shard: {}}
              where_additional: ["score > %s OR score = 0"]
`, engine, manual))
			path := filepath.Join(root, "pgxgen.yaml")
			cfg, err := config.LoadV2Config(path)
			require.NoError(t, err)
			o := NewOrchestrator(logger.New(), cfg, path)
			require.NoError(t, o.Validate())
			_, err = o.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			query, err := os.ReadFile(filepath.Join(root, "q", "items_gen.sql"))
			require.NoError(t, err)
			first, after, ok := strings.Cut(string(query), "-- name: PageAfter :many")
			require.True(t, ok)
			require.Contains(t, first, "-- name: Page :many")
			require.NotContains(t, first, "created_at >")
			require.NotContains(t, string(query), "OFFSET")
			for _, sql := range []string{first, after} {
				require.Contains(t, sql, "AND (score > "+manual+" OR score = 0)")
				require.Contains(t, sql, "AND deleted_at IS NULL ORDER BY created_at ASC, shard ASC, id ASC LIMIT")
			}
			if engine == "postgresql" {
				require.Contains(t, first, "LIMIT $3;")
				require.Contains(t, after, "AND (created_at > $3 OR (created_at = $3 AND (shard > $4 OR (shard = $4 AND id > $5))))")
				require.Contains(t, after, "LIMIT $6;")
			} else {
				require.Contains(t, after, "AND (created_at > ? OR (created_at = ? AND (shard > ? OR (shard = ? AND id > ?))))")
			}
			goFile, err := os.ReadFile(filepath.Join(root, "store", "items_gen.sql.go"))
			require.NoError(t, err)
			require.Contains(t, strings.Join(strings.Fields(string(goFile)), " "), args)
			cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}

func TestCursorValidation(t *testing.T) {
	for _, tc := range []struct{ name, options, want string }{
		{"unknown", "find: {cursor: {columns: [unknown, id]}}", "unknown"},
		{"non-unique", "find: {cursor: {columns: [name]}}", "primary key"},
		{"duplicate", "find: {cursor: {columns: [id, id]}}", "duplicate"},
		{"nullable", "find: {cursor: {columns: [optional, id]}}", "nullable"},
		{"directions", "find: {cursor: {columns: [name ASC, id DESC]}}", "not found"},
		{"offset", "find: {cursor: {columns: [id]}, limit: true}", "OFFSET"},
		{"order", "find: {cursor: {columns: [id]}, order: {by: name}}", "order"},
		{"collision", "find: {cursor: {columns: [id]}}, total: {name: FindUsersAfter}", "FindUsersAfter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, path := setupTestProject(t)
			require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte("CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT NOT NULL, optional TEXT);"), 0o600))
			require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    tables:
      users:
        primary_column: name
        queries_dir: q
        crud:
          methods: {%s}
`, tc.options), 0o600))
			cfg, err := config.LoadV2Config(path)
			require.NoError(t, err)
			o := NewOrchestrator(logger.New(), cfg, path)
			require.ErrorContains(t, o.Validate(), tc.want)
			for _, opts := range []GenerateOpts{{DryRun: true}, {}} {
				_, err = o.Generate(t.Context(), opts)
				require.ErrorContains(t, err, tc.want)
			}
			require.NoDirExists(t, filepath.Join(root, "q"))
		})
	}
}

func TestCursorCatalogKey(t *testing.T) {
	for _, tc := range []struct{ name, ddl, cols, want string }{
		{"no PK", "CREATE TABLE users(id INTEGER NOT NULL);", "id", "no declared primary key"},
		{"ambiguous", "CREATE TABLE a.users(id INTEGER PRIMARY KEY); CREATE TABLE b.users(id INTEGER PRIMARY KEY);", "id", "ambiguous"},
		{"wrong order", "CREATE TABLE users(id INTEGER NOT NULL, shard INTEGER NOT NULL, PRIMARY KEY (id, shard));", "shard, id", "primary key"},
		{"partial", "CREATE TABLE users(id INTEGER NOT NULL, shard INTEGER NOT NULL, PRIMARY KEY (id, shard));", "id", "primary key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, path := setupTestProject(t)
			require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte(tc.ddl), 0o600))
			cfg := newTestConfig(false)
			s := &cfg.Schemas[0]
			s.Engine, s.SchemaDir = "postgresql", "schema.sql"
			s.Tables["users"] = config.TableConfig{
				PrimaryColumn: "id",
				Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
					"find": {Cursor: &config.CursorConfig{Columns: strings.Split(tc.cols, ", ")}},
				}},
			}
			o := NewOrchestrator(logger.New(), cfg, path)
			require.ErrorContains(t, o.Validate(), tc.want)
		})
	}
}

func TestCursorSQLiteStorage(t *testing.T) {
	for _, tc := range []struct{ declaration, want string }{
		{"(id DATE NOT NULL PRIMARY KEY)", "use INTEGER"},
		{"(id datetime NOT NULL PRIMARY KEY)", "use INTEGER"},
		{"(id TIMESTAMP NOT NULL PRIMARY KEY)", "use INTEGER"},
		{"(id TIMESTAMP(3) NOT NULL PRIMARY KEY)", "use INTEGER"},
		{"(id TEXT PRIMARY KEY)", "nullable"},
		{"(id INTEGER PRIMARY KEY DESC)", "nullable"},
		{"(id TEXT PRIMARY KEY NOT NULL)", ""},
		{"(id TEXT PRIMARY KEY) WITHOUT ROWID", ""},
		{"(id TEXT PRIMARY KEY) STRICT", ""},
	} {
		t.Run(tc.declaration, func(t *testing.T) {
			root, path := setupTestProject(t)
			ddl := "CREATE TABLE users" + tc.declaration
			require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte(ddl+";"), 0o600))
			cfg := newTestConfig(false)
			s := &cfg.Schemas[0]
			s.Engine, s.SchemaDir = "sqlite", "schema.sql"
			s.Tables["users"] = config.TableConfig{Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
				"find": {Cursor: &config.CursorConfig{Columns: []string{"id"}}},
			}}}
			o := NewOrchestrator(logger.New(), cfg, path)
			err := o.Validate()
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.want)
			}
		})
	}
}

func TestCursorSingleKey(t *testing.T) {
	for _, tc := range []struct{ engine, ddl, expected string }{
		{"postgresql", `CREATE TABLE users("select" INTEGER PRIMARY KEY);`, `WHERE "select" < $1 ORDER BY "select" DESC LIMIT $2;`},
		{"mysql", "CREATE TABLE users(`Select` INTEGER PRIMARY KEY);", "WHERE `Select` < ? ORDER BY `Select` DESC LIMIT ?;"},
		{"sqlite", `CREATE TABLE users("select" INTEGER PRIMARY KEY);`, `WHERE "select" < ? ORDER BY "select" DESC LIMIT ?;`},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			root, path := setupTestProject(t)
			require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte(tc.ddl), 0o600))
			cfg := newTestConfig(false)
			s := &cfg.Schemas[0]
			s.Engine, s.SchemaDir = tc.engine, "schema.sql"
			s.Tables["users"] = config.TableConfig{Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
				"find": {Cursor: &config.CursorConfig{Columns: []string{"select"}}},
			}}}
			o := NewOrchestrator(logger.New(), cfg, path)
			_, err := o.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			first, after, ok := strings.Cut(projectTree(t, root)[usersSQL], "-- name: FindUsersAfter :many")
			require.True(t, ok)
			require.NotContains(t, first, "WHERE")
			require.Contains(t, after, tc.expected)
		})
	}
}
