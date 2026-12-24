package cli_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

func runProject(t *testing.T, path, command string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	return cli.NewApp("test").Run(ctx, append([]string{"pgxgen", "--config", path}, strings.Fields(command)...))
}

func TestPreflightBeforeWrites(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: first
    engine: sqlite
    schema_dir: schema.sql
    models: {output_dir: models, package_name: models}
    defaults: {queries_dir: queries, output_dir: store, constants: {include_column_names: true}}
    tables: {users: {crud: {methods: {find: {}}}}}
  - name: second
    engine: sqlite
    schema_dir: schema.sql
    %s
`
	const dirs = "defaults: {queries_dir: sql}"
	for _, tc := range []struct{ name, fields, want string }{
		{"primary", dirs + "\n    tables: {users: {primary_column: other, crud: {methods: {delete: {}}}}}", `primary_column "other" not found`},
		{"table", dirs + "\n    tables: {missing: {}}", `table "missing" not found`},
		{"soft delete", dirs + "\n    tables: {users: {soft_delete: {column: dropped}}}", "soft_delete.column"},
		{"where inherited", "defaults: {queries_dir: sql, crud: {methods: {find: {where: {missing: {}}}}}}\n    tables: {users: {crud: {methods: {find: null}}}}", "find.where"},
		{"skip", dirs + "\n    tables: {users: {crud: {methods: {create: {skip_columns: [missing]}}}}}", "create.skip_columns"},
		{"fixed", dirs + "\n    tables: {users: {crud: {methods: {create: {column_values: {missing: '42'}}}}}}", "create.column_values"},
		{"returning", dirs + "\n    tables: {users: {crud: {methods: {create: {returning: 'id, stale'}}}}}", "create.returning"},
		{"qualified", dirs + "\n    tables: {users: {crud: {methods: {find: {where: {users.missing: {}}}}}}}", "find.where"},
		{"wrong qualifier", dirs + "\n    tables: {users: {crud: {methods: {find: {where: {bogus.id: {}}}}}}}", "find.where"},
		{"wrong schema", dirs + "\n    tables: {main.users: {crud: {methods: {find: {where: {bogus.users.id: {}}}}}}}", "find.where"},
		{"trim order", dirs + "\n    tables: {users: {crud: {methods: {find: {order: {by: ' bad '}}}}}}", "find.order.by"},
		{"empty SET", dirs + "\n    tables: {users: {primary_column: id, crud: {methods: {update: {skip_columns: [id, name, deleted_at]}}}}}", "update.skip_columns"},
		{"order", dirs + "\n    tables: {users: {crud: {methods: {find: {order: {by: other}}}}}}", "find.order.by"},
		{"direction", dirs + "\n    tables: {users: {crud: {methods: {find: {order: {by: id, direction: up}}}}}}", "find.order.direction"},
		{"method", dirs + "\n    tables: {users: {crud: {methods: {delte: {}}}}}", "delte"},
		{"queries", "tables: {users: {crud: {methods: {get: {}}}}}", "queries_dir"},
		{"output occupied", "tables: {users: {queries_dir: schema.sql, crud: {methods: {get: {}}}}}", "queries_dir"},
		{"custom", "custom_queries: [{table: unknown, name: Load, type: one, sql: SELECT 1}]", "custom_queries"},
	} {
		commands := []string{"validate", "generate", "generate crud", "generate --dry-run", "generate all", "watch"}
		if tc.name == "primary" || tc.name == "table" || tc.name == "soft delete" {
			commands = append(commands, "generate models", "generate constants")
		}
		for _, command := range commands {
			t.Run(tc.name+"/"+command, func(t *testing.T) {
				path := writeFilterProject(t, fmt.Sprintf(cfg, tc.fields))
				err := runProject(t, path, command)
				require.ErrorContains(t, err, "second")
				require.ErrorContains(t, err, tc.want)
				files, err := os.ReadDir(filepath.Dir(path))
				require.NoError(t, err)
				require.Len(t, files, 2, "invalid second schema must leave the first untouched")
			})
		}
	}
}

func TestPreflightTargets(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    %s
`
	for _, tc := range []struct{ fields, field, fail, pass string }{
		{"models: {package_name: m}\n    tables: {users: {queries_dir: sql, crud: {methods: {get: {}}}}}", "output_dir", "generate models", "generate crud"},
		{"models: {output_dir: m, package_name: m}\n    tables: {users: {crud: {methods: {get: {}}}}}", "queries_dir", "generate crud", "generate models"},
		{"tables: {users: {queries_dir: sql, constants: {}, crud: {methods: {get: {}}}}}", "output_dir", "generate constants", "generate crud"},
		{"sqlc: {}\n    tables: {users: {queries_dir: queries, crud: {methods: {find: {}}}}}", "output_dir", "generate --dry-run", "generate crud"},
		{"sqlc: {}\n    tables: {users: {output_dir: store, constants: {}}}", "queries_dir", "generate --dry-run", "generate constants"},
	} {
		t.Run(tc.fail, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(cfg, tc.fields))
			for _, command := range []string{"validate", "generate", tc.fail, "watch"} {
				require.ErrorContains(t, runProject(t, path, command), tc.field, "%s", command)
			}
			files, err := os.ReadDir(filepath.Dir(path))
			require.NoError(t, err)
			require.Len(t, files, 2)
			require.NoError(t, runProject(t, path, tc.pass))
		})
	}
}

func TestPreflightSQLExpressions(t *testing.T) {
	path := writeFilterProject(t, `version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: schema.sql
    defaults:
      crud:
        methods:
          find: &lookup
            where: {"lower(name)": {value: "lower($1)"}, public.users.id: {}}
            order: {by: "lower(name)"}
          get: {where: {stale: {}}}
    tables:
      public.users:
        queries_dir: queries
        primary_column: id
        crud:
          methods:
            find: *lookup
            get: {where: {name: {}}}
            update:
              skip_columns: [id]
              column_values: {name: "upper(name)"}
              where_additional: ["deleted_at IS NULL"]
              returning: "coalesce(name, current_user, 'unknown') AS label, id"
    custom_queries:
      - {name: Count, table: public.users, type: one, sql: SELECT count(*) FROM users}
      - {name: Check, output_dir: extra, type: one, sql: SELECT 1}
`)
	for _, command := range []string{"validate", "generate --dry-run", "generate"} {
		require.NoError(t, runProject(t, path, command))
	}
	require.FileExists(t, filepath.Join(filepath.Dir(path), "queries", "public_users_gen.sql"))
	require.FileExists(t, filepath.Join(filepath.Dir(path), "extra", "custom_check_gen.sql"))
}

func TestPreflightHandwrittenSQL(t *testing.T) {
	for _, input := range []string{"queries", "queries/names.sql", "queries/*.sql"} {
		t.Run(input, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(`version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    sqlc: {defaults: {sql_package: database/sql}}
    tables: {users: {queries_dir: "%s", output_dir: store}}
`, input))
			dir := filepath.Dir(path)
			require.NoError(t, os.Mkdir(filepath.Join(dir, "queries"), 0o700))
			src := []byte("-- name: ListNames :many\nSELECT name FROM users;\n")
			sql := filepath.Join(dir, "queries", "names.sql")
			require.NoError(t, os.WriteFile(sql, src, 0o600))
			for _, command := range []string{"validate", "generate --dry-run", "generate"} {
				require.NoError(t, runProject(t, path, command))
			}
			require.FileExists(t, filepath.Join(dir, "store", "names.sql.go"))
			got, err := os.ReadFile(sql)
			require.NoError(t, err)
			require.Equal(t, src, got)
		})
	}
}

func TestPreflightSQLCSources(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: first
    engine: sqlite
    schema_dir: schema.sql
    tables: {users: {queries_dir: first, crud: {methods: {find: {}}}}}
  - name: second
    engine: sqlite
    schema_dir: schema.sql
    sqlc: {defaults: {sql_package: database/sql}}
    tables: {users: {queries_dir: "%s", output_dir: store}}
`
	for _, input := range []string{"missing", "missing/*.sql", "empty"} {
		for _, command := range []string{"validate", "generate --dry-run", "generate", "watch"} {
			t.Run(input+"/"+command, func(t *testing.T) {
				path := writeFilterProject(t, fmt.Sprintf(cfg, input))
				dir := filepath.Dir(path)
				require.NoError(t, os.Mkdir(filepath.Join(dir, "empty"), 0o700))
				err := runProject(t, path, command)
				require.ErrorContains(t, err, "second")
				require.ErrorContains(t, err, "users")
				require.ErrorContains(t, err, input)
				require.NoDirExists(t, filepath.Join(dir, "first"))
				require.NoDirExists(t, filepath.Join(dir, ".pgxgen"))
			})
		}
	}
	for _, input := range []string{"queries", "queries/*.sql", "queries/custom_listusers_gen.sql", "first"} {
		t.Run("planned/"+input, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(cfg, input)+`    custom_queries: [{name: ListUsers, output_dir: queries, type: many, sql: SELECT name FROM users}]
`)
			for _, command := range []string{"validate", "generate --dry-run", "generate"} {
				require.NoError(t, runProject(t, path, command))
			}
		})
	}
	t.Run("other table creates the shared input", func(t *testing.T) {
		path := writeFilterProject(t, strings.Replace(fmt.Sprintf(cfg, "queries"), "tables: {users: {queries_dir: \"queries\", output_dir: store}}", "tables: {users: {queries_dir: queries, output_dir: store}, posts: {queries_dir: queries, output_dir: store, crud: {methods: {find: {}}}}}", 1))
		dir := filepath.Dir(path)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(writeSchema+"CREATE TABLE posts(id INTEGER);"), 0o600))
		require.NoError(t, runProject(t, path, "validate"))
		require.NoError(t, runProject(t, path, "generate"))
		require.FileExists(t, filepath.Join(dir, "store", "posts_gen.sql.go"))
	})
	t.Run("shared models module required for generation and full preview", func(t *testing.T) {
		path := writeFilterProject(t, fmt.Sprintf(cfg, "first")+`    models: {output_dir: models, package_name: models}
`)
		require.NoError(t, runProject(t, path, "generate models --dry-run"))
		for _, command := range []string{"generate --dry-run", "generate"} {
			require.ErrorContains(t, runProject(t, path, command), "models.package_path")
		}
		require.NoDirExists(t, filepath.Join(filepath.Dir(path), "first"))
	})
}

func TestPreflightCustomUpdate(t *testing.T) {
	path := writeFilterProject(t, `version: "2"
templates: {crud_dir: templates}
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: queries}
    tables:
      users:
        primary_column: id
        crud: {methods: {update: {skip_columns: [id, name, deleted_at]}}}
`)
	dir := filepath.Join(filepath.Dir(path), "templates", "sqlite")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.ErrorContains(t, runProject(t, path, "validate"), "update.skip_columns")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "update.sql.tmpl"), []byte("UPDATE users SET name = UPPER(name) {{ .WhereClause }};"), 0o600))
	require.NoError(t, runProject(t, path, "generate"))
}
