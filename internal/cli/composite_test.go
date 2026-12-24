package cli_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

const compositeSchema = `CREATE TABLE user_roles (
 role_id INTEGER NOT NULL,
 user_id INTEGER NOT NULL,
 label VARCHAR(32) NOT NULL,
 tenant_id INTEGER NOT NULL,
 PRIMARY KEY (user_id, role_id)
);`

const compositeConfig = `version: "2"
schemas:
  - name: main
    engine: %s
    schema_dir: schema.sql
    models: {output_dir: models, package_name: models, sql_package: database/sql}
    sqlc: {defaults: {sql_package: database/sql}}
    defaults:
      queries_dir: queries
      output_dir: store
      crud:
        methods:
          update: {where: {tenant_id: {}}, skip_columns: [tenant_id]}
    tables:
      user_roles:
        primary_columns: [user_id, role_id]
        crud:
          methods:
            get: {where: {tenant_id: {}, " user_id ": {}, " user_roles.user_id ": {}}}
            update: {}
            delete: {where: {tenant_id: {}}}
`

func TestCompositeGeneration(t *testing.T) {
	for _, engine := range []string{"postgresql", "sqlite", "mysql"} {
		t.Run(engine, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(compositeConfig, engine))
			root := filepath.Dir(path)
			require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/roles\n\ngo 1.27.0\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte(compositeSchema), 0o600))
			var last string
			for _, command := range []string{"validate", "generate", "generate"} {
				require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, command}))
				if command == "validate" {
					continue
				}
				data, err := os.ReadFile(filepath.Join(root, "queries", "user_roles_gen.sql"))
				require.NoError(t, err)
				sql := string(data)
				if engine == "postgresql" {
					require.Equal(t, 2, strings.Count(sql, "WHERE user_id=$1 AND role_id=$2 AND tenant_id=$3"))
					require.Contains(t, sql, "SET label=$1\nWHERE user_id=$2 AND role_id=$3 AND tenant_id=$4")
				} else {
					require.Equal(t, 3, strings.Count(sql, "WHERE user_id=? AND role_id=? AND tenant_id=?"))
					require.Contains(t, sql, "SET label=?\nWHERE")
				}
				if last != "" {
					require.Equal(t, last, sql)
				}
				last = sql
			}
			source, err := os.ReadFile(filepath.Join(root, "store", "user_roles_gen.sql.go"))
			require.NoError(t, err)
			require.Contains(t, string(source), "GetUserRole(")
			require.Contains(t, string(source), "UpdateUserRole(")
			require.Contains(t, string(source), "DeleteUserRole(")
			require.Contains(t, string(source), "models.UserRole")
			require.NotContains(t, string(source), "UserID_2")
			cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
		})
	}
}

func TestCompositeValidation(t *testing.T) {
	const cfg = `version: "2"
schemas:
 - name: main
   engine: %s
   schema_dir: schema.sql
   defaults: {queries_dir: queries}
   tables:
     users:
       %s
       crud: {methods: {update: %s}}
`
	for _, tc := range []struct{ engine, key, method, want string }{
		{"sqlite", "primary_columns: []", "{}", "primary_columns"},
		{"sqlite", "primary_columns: null", "{where: {name: {}}}", "primary_columns"},
		{"sqlite", "primary_columns: [id, null]", "{}", "primary_columns"},
		{"sqlite", "primary_columns: [id, '  ']", "{}", "primary_columns"},
		{"sqlite", "primary_columns: [id, id]", "{}", "duplicate"},
		{"mysql", "primary_columns: [ID, id]", "{}", "duplicate"},
		{"postgresql", "primary_columns: [id, missing]", "{}", "missing"},
		{"postgresql", "primary_columns: [id, name]\n       primary_column: id", "{}", "primary_column"},
		{"sqlite", "primary_columns: [id, name]\n       primary_column: ''", "{}", "primary_column"},
		{"sqlite", "primary_columns: [id, name]", "{skip_columns: [deleted_at]}", "empty SET"},
		{"mysql", "primary_columns: [ID, name]", "{column_values: {id: '42'}}", "column_values"},
		{"sqlite", "primary_columns: [id, deleted_at]", "{column_values: {name: '1, id=42'}}", "column_values.name"},
		{"mysql", "primary_columns: [id, deleted_at]", "{column_values: {name: 'concat(name, name), id=42'}}", "column_values.name"},
		{"postgresql", "primary_columns: [id, deleted_at]", "{column_values: {name: 'name; UPDATE users SET id=42'}}", "column_values.name"},
		{"sqlite", "primary_columns: [id, name]\n       soft_delete: {column: name}", "{}", "soft_delete"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(cfg, tc.engine, tc.key, tc.method))
			for _, command := range []string{"validate", "generate --dry-run", "generate crud"} {
				err := runProject(t, path, command)
				require.ErrorContains(t, err, tc.want)
				require.NoDirExists(t, filepath.Join(filepath.Dir(path), "queries"))
			}
		})
	}
}
