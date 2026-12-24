package cli_test

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
	urfave "github.com/urfave/cli/v3"
)

func explainFixture(t *testing.T, ddl, yaml string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{"schema.sql": ddl, "pgxgen.yaml": yaml, "go.mod": "module example.org/fixture\n\ngo 1.27.0\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0o600))
	}
	return root
}

func explainCLI(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	tree := func() map[string]time.Time {
		t.Helper()
		result := map[string]time.Time{}
		require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err == nil {
				result[path] = info.ModTime()
			}
			return err
		}))
		return result
	}
	before := tree()
	var out bytes.Buffer
	app := cli.NewApp("test")
	app.Writer = &out
	app.ExitErrHandler = func(context.Context, *urfave.Command, error) {}
	err := app.Run(t.Context(), append([]string{"pgxgen", "--config", filepath.Join(root, "pgxgen.yaml"), "explain"}, args...))
	require.Equal(t, before, tree())
	return out.String(), err
}

func TestExplainProject(t *testing.T) {
	root := explainFixture(t, `CREATE TABLE users (
 id INTEGER PRIMARY KEY, tenant_id INTEGER NOT NULL, name TEXT NOT NULL, nickname TEXT NOT NULL, deleted_at DATETIME
);`, `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    models:
      output_dir: model
      package_name: model
      output_file_name: rows.go
      sql_package: database/sql
      type_overrides: [{sql_type: text, go_type: CustomText}]
    sqlc:
      keep_generated_config: true
      defaults: {sql_package: database/sql, query_parameter_limit: 2}
      overrides:
        rename: {user: Account, name: Label}
        columns: [{column: users.name, go_type: string}]
    defaults:
      queries_dir_prefix: sql
      output_dir_prefix: repo
      crud:
        infer_primary_key: true
        methods:
          update: {skip_columns: [deleted_at], where: {tenant_id: {}}}
          find: {name: List, order: {by: id, direction: ASC}, limit: true}
    tables:
      users:
        soft_delete: {column: deleted_at}
        output_dir: store
        sqlc: {query_parameter_limit: 0}
        crud:
          methods:
            find: {name: Browse}
            update: {skip_columns: [deleted_at]}
`)
	first, err := explainCLI(t, root, "main.users")
	require.NoError(t, err)
	again, err := explainCLI(t, root, "main.users")
	require.NoError(t, err)
	require.Equal(t, first, again)
	for _, fragment := range []string{
		"main.users", "sqlite", "sql/users/users_gen.sql", "defaults.queries_dir_prefix", "store/users_gen.sql.go", "tables.users.output_dir", "query_parameter_limit 0",
		"model/rows.go", "Account", "Label string", "sqlc.overrides.columns", "nickname", "CustomText", "models.type_overrides", "sqlc.overrides.rename",
		"defaults.crud.infer_primary_key", "tables.users.crud.methods.update.skip_columns", "defaults.crud.methods.update.where",
		"tables.users.crud.methods.find.name", "defaults.crud.methods.find.order", "-- name: Browse :many", "WHERE deleted_at IS NULL ORDER BY id ASC LIMIT ? OFFSET ?",
		"WHERE id=? AND tenant_id=?",
	} {
		require.Contains(t, first, fragment)
	}
	require.NotContains(t, first, root)
	app := cli.NewApp("test")
	require.NoError(t, app.Run(t.Context(), []string{"pgxgen", "--config", filepath.Join(root, "pgxgen.yaml"), "generate"}))
	sql, err := os.ReadFile(filepath.Join(root, "sql", "users", "users_gen.sql"))
	require.NoError(t, err)
	require.Contains(t, first, string(sql))
}

func TestExplainLocalModels(t *testing.T) {
	for _, engine := range []string{"sqlite", "mysql", "postgresql"} {
		t.Run(engine, func(t *testing.T) {
			root := explainFixture(t, "CREATE TABLE users(id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL, joined_at TIMESTAMP);", `version: "2"
schemas:
  - name: foo
    engine: `+engine+`
    schema_dir: schema.sql
    sqlc:
      keep_generated_config: true
      defaults: {emit_exact_table_names: true, emit_db_tags: true}
      overrides:
        rename: {users: Members, name: Title}
        columns: [{column: users.name, go_type: string}]
    defaults:
      queries_dir: queries
      output_dir_prefix: repo
      package_prefix: read_
      package_suffix: _pkg
    tables:
      users:
        primary_column: id
        crud: {methods: {get: {}}}
`)
			tmp := t.TempDir()
			for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
				t.Setenv(key, tmp)
			}
			first, err := explainCLI(t, root, "foo.users")
			require.NoError(t, err)
			for _, fragment := range []string{"read_users_pkg.Members", "repo/read_users_pkg/models.go", "Title string", "JoinedAt sql.NullTime", "sqlc.overrides.columns", "tables.users.primary_column", "GetUser", "WHERE id"} {
				require.Contains(t, first, fragment)
			}
			next, err := explainCLI(t, root, "foo.users")
			require.NoError(t, err)
			require.Equal(t, first, next)
			list, err := os.ReadDir(tmp)
			require.NoError(t, err)
			require.Empty(t, list)
			require.NoError(t, os.Mkdir(filepath.Join(root, "queries"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(root, "queries", "broken.sql"), []byte("-- name: Broken :one\nSELECT y FROM missing;"), 0o600))
			out, err := explainCLI(t, root, "foo.users")
			require.ErrorContains(t, err, "run sqlc")
			require.Empty(t, out)
		})
	}
}

func TestExplainSelection(t *testing.T) {
	root := explainFixture(t, `CREATE SCHEMA shop; CREATE SCHEMA account;
CREATE TABLE shop.users(id BIGINT PRIMARY KEY);
CREATE TABLE account.users(id BIGINT PRIMARY KEY);`, `version: "2"
schemas:
 - name: main
   engine: postgresql
   schema_dir: schema.sql
   defaults: {queries_dir_prefix: q}
   tables:
     shop.users: {primary_columns: [id], crud: {methods: {get: {}}}}
     account.users: {primary_column: id, crud: {methods: {get: {}}}}
`)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "usage:"},
		{[]string{"users"}, "schema.table"},
		{[]string{"main.users"}, "main.account.users or main.shop.users"},
		{[]string{"other.users"}, "unknown project schema"},
		{[]string{"main.bad.users"}, "unknown table"},
		{[]string{"main.shop.users", "main.account.users"}, "usage:"},
	} {
		out, err := explainCLI(t, root, tc.args...)
		require.ErrorContains(t, err, tc.want)
		require.Empty(t, out)
	}
	out, err := explainCLI(t, root, "main.shop.users")
	require.NoError(t, err)
	require.Contains(t, out, "q/shop_users/shop_users_gen.sql")
	require.Contains(t, out, "FROM shop.users")
	require.Contains(t, out, "tables.shop.users.primary_columns")
	require.NotContains(t, out, "account.")
	require.NotContains(t, out, "Go package")
}

func TestExplainAmbiguousCatalog(t *testing.T) {
	root := explainFixture(t, `CREATE TABLE a.users(id BIGINT PRIMARY KEY); CREATE TABLE b.users(id BIGINT PRIMARY KEY);`, `version: "2"
schemas:
 - name: main
   engine: postgresql
   schema_dir: schema.sql
   tables:
     users: {}
`)
	report, err := explainCLI(t, root, "main.users")
	require.ErrorContains(t, err, "ambiguous table")
	require.Empty(t, report)
}

func TestExplainSharedModelsWithoutCompiler(t *testing.T) {
	root := explainFixture(t, `CREATE SCHEMA shop; CREATE TABLE shop.users(id BIGINT PRIMARY KEY, name TEXT NOT NULL);`, `version: "2"
schemas:
 - name: main
   engine: postgresql
   schema_dir: schema.sql
   models: {output_dir: shared, package_name: shared, sql_package: database/sql}
   defaults:
     output_dir: repo
     queries_dir: generated
     crud: {auto_clean: true, methods: {get: {name: Lookup}}}
   sqlc:
     overrides:
       types: [{db_type: text, go_type: CustomName}]
       rename: {shop_user: Person}
   tables:
     shop.users: {primary_column: id, crud: {methods: {get: {}}}}
`)
	require.NoError(t, os.Remove(filepath.Join(root, "go.mod")))
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, root)
	}
	out, err := explainCLI(t, root, "main.users")
	require.NoError(t, err)
	for _, fragment := range []string{"main.shop.users", "shared.Person", "Name CustomName [sqlc.overrides.types]", "get -> Lookup [defaults.crud.methods.get.name]", "generated/shop_users_gen.sql", "repo/shop_users_gen.sql.go"} {
		require.Contains(t, out, fragment)
	}
	again, err := explainCLI(t, root, "main.shop.users")
	require.NoError(t, err)
	require.Equal(t, out, again)
}

func TestExplainGroupedPackage(t *testing.T) {
	root := explainFixture(t, `CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT);
CREATE TABLE notes (id INTEGER PRIMARY KEY);`, `version: "2"
schemas:
 - name: main
   engine: sqlite
   schema_dir: schema.sql
   defaults: {output_dir: store, queries_dir_prefix: queries}
   sqlc: {defaults: {emit_interface: true}}
   tables:
     notes:
       primary_column: id
       crud: {methods: {get: {}}}
     users:
       queries_dir: feed
       output_dir: alias
       constants: {}
       primary_column: id
       crud: {methods: {get: {}}}
`)
	require.NoError(t, os.Mkdir(filepath.Join(root, "store"), 0o700))
	if err := os.Symlink("store", filepath.Join(root, "alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	out, err := explainCLI(t, root, "main.users")
	require.NoError(t, err)
	for _, fragment := range []string{"feed/users_gen.sql [tables.users.queries_dir]", "Go package  store in store", "store/users_gen.sql.go", "store/models.go", "store.User", "alias/constants_gen.go", "tables.users.constants", "GetUser"} {
		require.Contains(t, out, fragment)
	}
	require.NotContains(t, out, "GetNote")
}

func TestExplainLocalRuleInputs(t *testing.T) {
	for _, tc := range []struct{ dialect, columns, rule, field string }{
		{"postgresql", "id INTEGER PRIMARY KEY, name text NOT NULL, other text[]", "types: [{db_type: int4, go_type: string}, {db_type: text, go_type: int32}]", "Other []int32"},
		{"mysql", "id INT UNSIGNED PRIMARY KEY, name text NOT NULL", "types: [{db_type: int, go_type: string}]", "ID uint32"},
		{"postgresql", "id INTEGER PRIMARY KEY, name text NOT NULL", "columns: [{column: '*.name', go_type: int64}]", "Name int64"},
	} {
		t.Run(tc.dialect, func(t *testing.T) {
			root := explainFixture(t, "CREATE TABLE users("+tc.columns+");", `version: "2"
schemas:
  - name: main
    engine: `+tc.dialect+`
    schema_dir: schema.sql
    defaults: {queries_dir: q, output_dir: store}
    sqlc:
      overrides:
        `+tc.rule+`
    tables: {users: {primary_column: id, crud: {methods: {get: {}}}}}
`)
			report, err := explainCLI(t, root, "main.users")
			require.NoError(t, err)
			require.NoError(t, runProject(t, filepath.Join(root, "pgxgen.yaml"), "generate"))
			model, err := os.ReadFile(filepath.Join(root, "store", "models.go"))
			require.NoError(t, err)
			require.Contains(t, strings.Join(strings.Fields(string(model)), " "), tc.field)
			require.Contains(t, report, tc.field)
			require.NotContains(t, report, "matching sqlc.overrides")
			require.Contains(t, report, "sqlc override inputs")
			if strings.HasPrefix(tc.rule, "types") {
				require.Contains(t, report, "sqlc.overrides.types[0]")
				if tc.dialect == "postgresql" {
					require.Contains(t, report, "ID int32")
					require.Contains(t, report, "sqlc.overrides.types[1]")
				}
			} else {
				require.Contains(t, report, "sqlc.overrides.columns[0]")
				require.Contains(t, report, "*.name")
			}
		})
	}
}

func TestExplainTagOnly(t *testing.T) {
	for _, model := range []string{"", "models: {output_dir: model, package_name: model, sql_package: database/sql}"} {
		root := explainFixture(t, "CREATE TABLE users(id INTEGER PRIMARY KEY, name text NOT NULL);", `version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: schema.sql
    defaults: {queries_dir: q, output_dir: store}
    `+model+`
    sqlc:
      overrides:
        columns: [{column: users.name, go_struct_tag: 'json:"nick"'}]
    tables: {users: {primary_column: id, crud: {methods: {get: {}}}}}
`)
		out, err := explainCLI(t, root, "main.users")
		require.NoError(t, err)
		require.Contains(t, out, `json:"nick"`)
		require.Contains(t, out, "sqlc.overrides.columns")
		require.Contains(t, out, "go_struct_tag")
	}
}

func TestExplainCustomTemplate(t *testing.T) {
	root := explainFixture(t, "CREATE TABLE users(id int PRIMARY KEY, name text NOT NULL);", `version: "2"
templates: {crud_dir: custom}
schemas:
  - name: main
    engine: postgresql
    schema_dir: schema.sql
    defaults: {queries_dir: q, output_dir: store}
    sqlc: {}
    tables: {users: {primary_column: id, crud: {methods: {get: {}}}}}
`)
	path := filepath.Join(root, "custom", "postgresql", "get.sql.tmpl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("-- name: ByName :one\nSELECT * FROM users WHERE name = $1;"), 0o600))
	report, err := explainCLI(t, root, "main.users")
	require.NoError(t, err)
	require.NoError(t, runProject(t, filepath.Join(root, "pgxgen.yaml"), "generate"))
	sql, err := os.ReadFile(filepath.Join(root, "store", "users_gen.sql.go"))
	require.NoError(t, err)
	require.Contains(t, string(sql), "ByName(ctx context.Context, name string)")
	require.Contains(t, report, "-- name: ByName :one")
	require.Contains(t, report, "custom template: custom/postgresql/get.sql.tmpl")
	require.Contains(t, report, "input MethodName = GetUser")
	require.Contains(t, report, "input ReadWhere = WHERE id=$1")
	require.NotContains(t, report, "get -> GetUser")
	require.NotContains(t, report, "\n  WHERE id=$1 [key]")
}

func TestExplainOverlappingSchemaNames(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: schema.sql
    defaults: {queries_dir: q1}
    tables: {roles: {primary_column: id, crud: {methods: {get: {}}}}}
  - name: main.sales
    engine: postgresql
    schema_dir: schema.sql
    defaults: {queries_dir: q2}
    tables: {users: {primary_column: id, crud: {methods: {get: {}}}}}
`
	const ddl = "CREATE TABLE users(id int PRIMARY KEY); CREATE TABLE roles(id int PRIMARY KEY);"
	root := explainFixture(t, ddl, cfg)
	for _, target := range []string{"main.sales.users", "main.sales.public.users"} {
		report, err := explainCLI(t, root, target)
		require.NoError(t, err)
		require.Contains(t, report, "q2/users_gen.sql")
		require.NotContains(t, report, "q1/")
	}
	local := explainFixture(t, ddl, strings.Replace(cfg, "defaults: {queries_dir: q2}", "sqlc: {}\n    defaults: {queries_dir: q2, output_dir: store}", 1))
	out, err := explainCLI(t, local, "main.sales.users")
	require.NoError(t, err)
	require.Contains(t, out, "store/models.go")
	require.Contains(t, out, "ID int32")

	ambiguousConfig := strings.Replace(cfg, "roles:", "sales.users:", 1)
	ambiguousConfig = strings.Replace(ambiguousConfig, "tables: {users:", "tables: {public.users:", 1)
	ambiguous := explainFixture(t, ddl+" CREATE SCHEMA sales; CREATE TABLE sales.users(id int PRIMARY KEY);", ambiguousConfig)
	_, err = explainCLI(t, ambiguous, "main.sales.users")
	require.ErrorContains(t, err, "ambiguous")
	report, err := explainCLI(t, ambiguous, "main.sales.public.users")
	require.NoError(t, err)
	require.Contains(t, report, "q2/public_users_gen.sql")
}

func TestExplainFilterSources(t *testing.T) {
	for _, tc := range []struct{ key, where, want string }{
		{"primary_column: id", "{id: {operator: '>', value: '0'}}", "WHERE id=$1 [key]"},
		{"primary_column: id", "{}", "WHERE id=$1 [key]"},
		{"primary_columns: [id]", "{id: {}}", "WHERE id=$1 [key]"},
		{"primary_columns: [id]", "{id: {operator: '>', value: '0'}}", "WHERE id=$1 AND id > 0 [tables.users.crud.methods.get.where, key]"},
		{"primary_column: id", "{id: {}, name: {}}", "WHERE id=$1 AND name=$2 [tables.users.crud.methods.get.where, key]"},
	} {
		root := explainFixture(t, "CREATE TABLE users(id int PRIMARY KEY, name text NOT NULL);", `version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: schema.sql
    defaults: {queries_dir: q}
    tables:
      users:
        `+tc.key+`
        crud: {methods: {get: {where: `+tc.where+`, where_additional: []}}}
`)
		report, err := explainCLI(t, root, "main.users")
		require.NoError(t, err)
		require.Contains(t, report, tc.want)
	}
}

func TestExplainWriteColumns(t *testing.T) {
	root := explainFixture(t, "CREATE TABLE users(id serial PRIMARY KEY, name text NOT NULL, note text DEFAULT 'ok', calc int GENERATED ALWAYS AS (length(name)) STORED);", `version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: schema.sql
    defaults:
      queries_dir: q
      crud: {infer_write_columns: true}
    tables:
      users:
        skip_default_columns: true
        primary_column: id
        crud: {methods: {create: {}, update: {}, batch_create: {}}}
`)
	out, err := explainCLI(t, root, "main.users")
	require.NoError(t, err)
	require.Equal(t, 3, strings.Count(out, "infer_write_columns true [defaults.crud.infer_write_columns]"))
	require.Equal(t, 2, strings.Count(out, "skip_default_columns true [tables.users.skip_default_columns]"))
	require.Equal(t, 3, strings.Count(out, "excluded [id, calc] [infer_write_columns]"))
	require.Equal(t, 2, strings.Count(out, "excluded [note] [skip_default_columns]"))
	require.NoError(t, runProject(t, filepath.Join(root, "pgxgen.yaml"), "generate"))
	sql, err := os.ReadFile(filepath.Join(root, "q", "users_gen.sql"))
	require.NoError(t, err)
	require.Contains(t, out, string(sql))
}

func TestExplainSQLiteNullableKey(t *testing.T) {
	root := explainFixture(t, "CREATE TABLE users(id TEXT PRIMARY KEY, name TEXT NOT NULL);", `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    tables: {users: {}}
`)
	out, err := explainCLI(t, root, "main.users")
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(out), "id text not null")
	require.Contains(t, strings.ToLower(out), "name text not null")
}

func TestExplainCustomPackage(t *testing.T) {
	root := explainFixture(t, "CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT NOT NULL);", `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    sqlc:
      packages: [{queries: ['manual/*.sql'], output_dir: second}]
    defaults: {queries_dir: q, output_dir: store}
    tables: {users: {primary_column: id, crud: {methods: {get: {}}}}}
    custom_queries:
      - {table: users, name: Other, type: many, output_dir: manual, sql: SELECT name FROM users;}
`)
	out, err := explainCLI(t, root, "main.users")
	require.NoError(t, err)
	require.NoError(t, runProject(t, filepath.Join(root, "pgxgen.yaml"), "generate"))
	for _, path := range []string{"store/users_gen.sql.go", "second/custom_other_gen.sql.go"} {
		require.FileExists(t, filepath.Join(root, path))
		require.Contains(t, out, path)
	}
}

func TestExplainQueryAlias(t *testing.T) {
	for _, models := range []string{"", "models: {output_dir: models, package_name: models, sql_package: database/sql}"} {
		root := explainFixture(t, "CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT NOT NULL);", `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    `+models+`
    sqlc: {}
    defaults: {queries_dir: q, output_dir: store}
    tables: {users: {primary_column: id, crud: {methods: {get: {}}}}}
`)
		path := filepath.Join(root, "pgxgen.yaml")
		require.NoError(t, runProject(t, path, "generate"))
		if err := os.Symlink("users_gen.sql", filepath.Join(root, "q", "abc.sql")); err != nil {
			t.Skipf("symlink: %v", err)
		}
		out, err := explainCLI(t, root, "main.users")
		require.NoError(t, err)
		require.NoError(t, runProject(t, path, "generate"))
		require.FileExists(t, filepath.Join(root, "store", "abc.sql.go"))
		require.Contains(t, out, "Go queries  store/abc.sql.go")
		require.NotContains(t, out, "store/users_gen.sql.go")
	}
}

func TestExplainCursor(t *testing.T) {
	for _, tc := range []struct{ method, source, direction, op string }{
		{"{}", "defaults.crud.methods.find.cursor", "ASC", ">"},
		{"{cursor: {columns: [id]}}", "tables.users.crud.methods.find.cursor", "DESC", "<"},
	} {
		root := explainFixture(t, "CREATE TABLE users(id INTEGER PRIMARY KEY, name text NOT NULL, deleted_at TIMESTAMP);", `version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: schema.sql
    sqlc: {}
    defaults:
      queries_dir: q
      output_dir: store
      crud:
        methods:
          find:
            name: PageAfter
            where: {name: {}}
            cursor: {columns: [id], direction: ASC}
    tables:
      users:
        soft_delete: {column: deleted_at}
        crud: {methods: {find: `+tc.method+`}}
`)
		out, err := explainCLI(t, root, "main.users")
		require.NoError(t, err)
		require.NoError(t, runProject(t, filepath.Join(root, "pgxgen.yaml"), "generate"))
		sql, err := os.ReadFile(filepath.Join(root, "q", "users_gen.sql"))
		require.NoError(t, err)
		require.Contains(t, out, string(sql))
		require.Contains(t, out, "find -> PageAfter [defaults.crud.methods.find.name]")
		require.Contains(t, out, "find -> PageAfterAfter [defaults.crud.methods.find.name + After via "+tc.source+"]")
		require.Contains(t, out, "WHERE name=$1 AND deleted_at IS NULL [defaults.crud.methods.find.where, soft delete]")
		require.Contains(t, out, "WHERE name=$1 AND id "+tc.op+" $2 AND deleted_at IS NULL [defaults.crud.methods.find.where, "+tc.source+", soft delete]")
		require.Equal(t, 2, strings.Count(out, "ORDER BY id "+tc.direction+" ["+tc.source+"]"))
		require.Contains(t, out, "LIMIT $2 ["+tc.source+"]")
		require.Contains(t, out, "LIMIT $3 ["+tc.source+"]")
		require.NotContains(t, out, "methods.find.limit")
		require.NotContains(t, out, "methods.find.order")
	}
}
