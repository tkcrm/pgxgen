package cli_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

const writeSchema = "CREATE TABLE users (id INT PRIMARY KEY, name TEXT NOT NULL, deleted_at TIMESTAMP);"

func writeFilterProject(t *testing.T, config string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(writeSchema), 0o600))
	path := filepath.Join(dir, "pgxgen.yaml")
	require.NoError(t, os.WriteFile(path, []byte(config), 0o600))
	return path
}

func TestWriteFiltersBeforeGeneration(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: first
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: first}
    tables:
      users: {crud: {methods: {find: {}}}}
  - name: second
    engine: %s
    schema_dir: schema.sql
    defaults: {queries_dir: second}
    tables:
      users: %s
`
	for _, tc := range []struct {
		engine, table, method string
	}{
		{"sqlite", "{crud: {methods: {delete: {}}}}", "delete"},
		{"mysql", "{crud: {methods: {update: null}}}", "update"},
		{"postgresql", "{soft_delete: {column: deleted_at}, crud: {methods: {delete: {}}}}", "delete"},
	} {
		for _, args := range [][]string{{"generate"}, {"generate", "crud"}, {"generate", "--dry-run"}, {"validate"}, {"watch"}} {
			t.Run(tc.engine+"/"+strings.Join(args, "_"), func(t *testing.T) {
				path := writeFilterProject(t, fmt.Sprintf(cfg, tc.engine, tc.table))
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				err := cli.NewApp("test").Run(ctx, append([]string{"pgxgen", "--config", path}, args...))
				files, readErr := os.ReadDir(filepath.Dir(path))
				require.NoError(t, readErr)
				require.Len(t, files, 2, "no output even for the earlier valid schema")
				require.ErrorContains(t, err, "second")
				require.ErrorContains(t, err, "tables.users.crud.methods."+tc.method)
				require.ErrorContains(t, err, "allow_all_rows")
			})
		}
	}
}

func TestWriteFilterDefaults(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults:
      queries_dir: queries
      crud: {methods: %s}
    tables:
      users: %s
`
	for _, tc := range []struct {
		name, defaults, table, wantErr string
	}{
		{"empty where overrides default", "{delete: {where: {id: {}}}}", "{crud: {methods: {delete: {where: {}}}}}", "allow_all_rows"},
		{"empty extra overrides default", "{update: {where_additional: ['id = 1']}}", "{crud: {methods: {update: {where_additional: []}}}}", "allow_all_rows"},
		{"empty key", "{}", "{primary_column: '  ', crud: {methods: {update: {}}}}", "primary_column"},
		{"blank column", "{}", "{crud: {methods: {delete: {where: {' ': {}}}}}}", "where"},
		{"blank operator", "{}", "{crud: {methods: {update: {where: {id: {operator: '  '}}}}}}", "where.id.operator"},
		{"blank value", "{}", "{crud: {methods: {delete: {where: {name: {value: '  '}}}}}}", "where.name.value"},
		{"blank expression", "{}", "{crud: {methods: {update: {where_additional: ['  ']}}}}", "where_additional"},
		{"string permission", "{}", "{crud: {methods: {delete: {allow_all_rows: 'yes'}}}}", "allow_all_rows"},
		{"legacy truthy value", "{}", "{crud: {methods: {update: {allow_all_rows: on}}}}", "allow_all_rows"},
		{"false", "{}", "{crud: {methods: {delete: {allow_all_rows: false}}}}", "allow_all_rows"},
		{"wrong method", "{}", "{crud: {methods: {find: {allow_all_rows: true}}}}", "allow_all_rows"},
		{"default with null override", "{delete: {allow_all_rows: true}}", "{crud: {methods: {delete: null}}}", "defaults.crud.methods.delete.allow_all_rows"},
		{"default with empty override", "{delete: {allow_all_rows: true}}", "{crud: {methods: {delete: {}}}}", "defaults.crud.methods.delete.allow_all_rows"},
		{"per method", "{}", "{crud: {methods: {delete: {allow_all_rows: true}, update: {}}}}", "methods.update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(cfg, tc.defaults, tc.table))
			err := cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "generate"})
			require.ErrorContains(t, err, tc.wantErr)
			require.NoDirExists(t, filepath.Join(filepath.Dir(path), "queries"))
		})
	}
}

func TestWriteFiltersGeneratedSQL(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: main
    engine: %s
    schema_dir: schema.sql
    defaults:
      queries_dir: queries
      crud:
        methods:
          update: {skip_columns: [id, deleted_at], where: {id: {}}}
          delete: {where_additional: ["name IS NOT NULL"]}
    tables:
      users: %s
`
	for _, engine := range []string{"sqlite", "postgresql", "mysql"} {
		for _, tc := range []struct {
			name, table string
			want        []string
			unfiltered  bool
		}{
			{"inherited", "{crud: {methods: {update: {}, delete: null}}}", []string{"WHERE id=", "DELETE FROM users WHERE (name IS NOT NULL)"}, false},
			{"opt in keeps filters", "{crud: {methods: {delete: {allow_all_rows: true}}}}", []string{"DELETE FROM users WHERE (name IS NOT NULL)"}, false},
			{"overridden", "{crud: {methods: {delete: {where_additional: ['id = 1']}}}}", []string{"DELETE FROM users WHERE (id = 1)"}, false},
			{"bulk", "{crud: {methods: {delete: {allow_all_rows: true, where_additional: []}, update: {allow_all_rows: true, where: {}}}}}", []string{"DELETE FROM users", "SET name="}, true},
			{"bulk soft delete", "{soft_delete: {column: deleted_at}, crud: {methods: {delete: {allow_all_rows: true, where_additional: []}}}}", []string{"UPDATE users", "SET deleted_at"}, true},
			{"reads", "{crud: {methods: {get: {}, find: {}, total: {}, exists: {}}}}", []string{"GetUser", "FindUsers", "TotalUsers", "ExistsUser"}, false},
		} {
			t.Run(engine+"/"+tc.name, func(t *testing.T) {
				path := writeFilterProject(t, fmt.Sprintf(cfg, engine, tc.table))
				require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "generate"}))
				sql, err := os.ReadFile(filepath.Join(filepath.Dir(path), "queries", "users_gen.sql"))
				require.NoError(t, err)
				if tc.unfiltered {
					require.NotContains(t, string(sql), "WHERE")
				}
				for _, want := range tc.want {
					require.Contains(t, string(sql), want)
				}
			})
		}
	}
}

func TestKeyedDeleteSQLite(t *testing.T) {
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 CLI unavailable")
	}
	path := writeFilterProject(t, `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: queries}
    tables:
      users:
        primary_column: id
        crud: {methods: {delete: {}}}
`)
	require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "generate"}))
	query, err := os.ReadFile(filepath.Join(filepath.Dir(path), "queries", "users_gen.sql"))
	require.NoError(t, err)
	sql := writeSchema + "INSERT INTO users (id, name) VALUES (1, 'a'), (2, 'b');\n" + string(query) + "SELECT id FROM users;"
	cmd := exec.CommandContext(t.Context(), sqlite, "-batch", "-init", os.DevNull, "-cmd", ".parameter set ?1 1", ":memory:", sql)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Equal(t, "2", strings.TrimSpace(string(out)))
}
