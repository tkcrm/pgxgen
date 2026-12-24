package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const inferConfig = `version: "2"
schemas:
  - name: main
    engine: %s
    schema_dir: schema.sql
    defaults: {queries_dir: queries, crud: {infer_primary_key: %s}}
    tables:
      %s:
        %s
        crud: {methods: %s}
`

func TestInferPrimaryKeyGeneration(t *testing.T) {
	for _, tc := range []struct{ engine, ddl, table, path, where string }{
		{"postgresql", "CREATE SCHEMA shop; CREATE TABLE shop.users(id int, tenant int, label text); ALTER TABLE shop.users ADD PRIMARY KEY(tenant,id); ALTER TABLE shop.users RENAME id TO uid;", "shop.users", "shop_users_gen.sql", "tenant=$1 AND uid=$2"},
		{"mysql", "CREATE TABLE users(id int, tenant int, label text, PRIMARY KEY(tenant,id)); ALTER TABLE users CHANGE id UserID int;", "users", "users_gen.sql", "tenant=? AND `UserID`=?"},
		{"sqlite", "CREATE TABLE users(id int, tenant int, label text, PRIMARY KEY(tenant,id)); ALTER TABLE users RENAME COLUMN id TO uid;", "users", "users_gen.sql", "tenant=? AND uid=?"},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(inferConfig, tc.engine, "true", tc.table, "", "{get: {}, update: {}, delete: null}"))
			dir := filepath.Dir(path)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(tc.ddl), 0o600))
			for _, command := range []string{"validate", "generate --dry-run", "generate crud"} {
				require.NoError(t, runProject(t, path, command))
			}
			b, err := os.ReadFile(filepath.Join(dir, "queries", tc.path))
			require.NoError(t, err)
			require.Contains(t, string(b), "SET label=")
			require.Contains(t, string(b), "\nWHERE tenant=")
			require.GreaterOrEqual(t, strings.Count(string(b), "WHERE "+tc.where), 2)
		})
	}
}

func TestInferPrimaryKeyOptions(t *testing.T) {
	for _, tc := range []struct{ name, enabled, key, methods, want string }{
		{"table true", "false", "infer_primary_key: true", "{get: {}, update: {}, delete: {}}", "SET name=?, deleted_at=?\nWHERE id=?"},
		{"keep key on insert", "true", "", "{create: {}, find: {}}", "INSERT INTO users (id, name, deleted_at)"},
		{"explicit legacy key", "true", "primary_column: name", "{update: {}}", "SET id=?, name=?, deleted_at=?\nWHERE name=?"},
		{"explicit list", "true", "primary_columns: [name]", "{update: {}}", "SET id=?, deleted_at=?\nWHERE name=?"},
		{"filter only", "true", "infer_primary_key: false", "{delete: {where: {name: {}}}}", "WHERE name=?;"},
		{"default off", "false", "", "{get: {}}", "FROM users LIMIT 1"},
		{"extra filter", "true", "", "{get: {where: {name: {}}}}", "WHERE id=? AND name=?"},
		{"soft delete", "true", "soft_delete: {column: deleted_at}", "{get: {}, delete: {}}", "WHERE id=? AND deleted_at IS NULL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(inferConfig, "sqlite", tc.enabled, "users", tc.key, tc.methods))
			require.NoError(t, runProject(t, path, "generate"))
			b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "queries", "users_gen.sql"))
			require.NoError(t, err)
			require.Contains(t, string(b), tc.want)
		})
	}
}

func TestInferPrimaryKeyPreflight(t *testing.T) {
	for _, tc := range []struct{ ddl, key, methods, want string }{
		{"CREATE TABLE users(id int);", "", "{delete: {}}", "no declared primary key"},
		{"CREATE TABLE users(id int UNIQUE);", "", "{get: {where: {id: {}}}}", "no declared primary key"},
		{"CREATE TABLE users(id int);", "", "{update: {allow_all_rows: true}}", "no declared primary key"},
		{"CREATE TABLE users(id int PRIMARY KEY); ALTER TABLE users DROP CONSTRAINT users_pkey;", "", "{delete: {}}", "no declared primary key"},
		{"CREATE SCHEMA shop; CREATE TABLE users(id int PRIMARY KEY); CREATE TABLE shop.users(code text PRIMARY KEY);", "", "{delete: {}}", "schema-qualified"},
		{writeSchema, "infer_primary_key: false", "{delete: {}}", "unfiltered write"},
		{writeSchema, "primary_column: missing", "{delete: {}}", "missing"},
		{writeSchema, "primary_column: ''", "{delete: {}}", "primary_column"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(inferConfig, "postgresql", "true", "users", tc.key, tc.methods))
			dir := filepath.Dir(path)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(tc.ddl), 0o600))
			for _, command := range []string{"validate", "generate --dry-run", "generate", "generate crud", "generate models", "generate constants", "generate sqlc", "watch"} {
				err := runProject(t, path, command)
				require.ErrorContains(t, err, tc.want, command)
				require.ErrorContains(t, err, "users")
				if tc.key == "" {
					require.ErrorContains(t, err, "infer_primary_key")
				}
				require.NoDirExists(t, filepath.Join(dir, "queries"))
			}
		})
	}
}

func TestInferPrimaryKeyMigration(t *testing.T) {
	path := writeFilterProject(t, `version: 1
sqlc:
  - schema_dir: schema.sql
    crud:
      tables:
        users:
          output_dir: queries
          methods:
            get: {}
            delete: {where: {name: {}}}
`)
	require.NoError(t, migrateFile(t, path))
	require.NotContains(t, readMigrationFile(t, path), "infer_primary_key")
	require.NoError(t, runProject(t, path, "generate crud"))
	dir := filepath.Dir(path)
	query := filepath.Join(dir, "queries", "users_gen.sql")
	legacy, err := os.ReadFile(query)
	require.NoError(t, err)
	require.Contains(t, string(legacy), "FROM users LIMIT 1")
	require.Contains(t, string(legacy), "DELETE FROM users WHERE name=$1")
	v2 := fmt.Sprintf(inferConfig, "postgresql", "false", "users", "", "{get: {}, delete: {where: {name: {}}}}")
	require.NoError(t, os.WriteFile(path, []byte(v2), 0o600))
	require.NoError(t, runProject(t, path, "generate crud"))
	current, err := os.ReadFile(query)
	require.NoError(t, err)
	require.Equal(t, legacy, current)
}

func TestInferPrimaryKeySharedModels(t *testing.T) {
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			cfg := fmt.Sprintf(compositeConfig, engine)
			path := writeFilterProject(t, cfg)
			dir := filepath.Dir(path)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/roles\n\ngo 1.27.0\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(compositeSchema), 0o600))
			require.NoError(t, runProject(t, path, "generate"))
			source := filepath.Join(dir, "store", "user_roles_gen.sql.go")
			explicit, err := os.ReadFile(source)
			require.NoError(t, err)
			cfg = strings.Replace(cfg, "primary_columns: [user_id, role_id]", "infer_primary_key: true", 1)
			require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))
			require.NoError(t, runProject(t, path, "generate"))
			inferred, err := os.ReadFile(source)
			require.NoError(t, err)
			require.Equal(t, explicit, inferred)
		})
	}
}

func TestInferPrimaryKeyUnsafeReplay(t *testing.T) {
	for _, tc := range []struct{ engine, table, ddl, want string }{
		{"postgresql", "public.users", "CREATE SCHEMA archive; CREATE TABLE users(id int PRIMARY KEY, code text); ALTER TABLE users SET SCHEMA archive; CREATE TABLE users(id int, code text PRIMARY KEY);", "SET SCHEMA"},
		{"postgresql", "shop.users", "CREATE SCHEMA shop; CREATE TABLE shop.users(id int PRIMARY KEY, code text); DROP SCHEMA shop CASCADE; CREATE SCHEMA shop; CREATE TABLE shop.users(id int, code text);", "DROP SCHEMA"},
		{"postgresql", "shop.users", "CREATE SCHEMA shop; CREATE TABLE shop.users(id int PRIMARY KEY); ALTER SCHEMA shop RENAME TO archive; CREATE SCHEMA shop; CREATE TABLE shop.users(id int);", "RENAME"},
		{"postgresql", "users", "CREATE TABLE users(id int PRIMARY KEY, code text); CREATE TABLE legacy_users() INHERITS (users);", "INHERIT"},
		{"postgresql", "users", "CREATE TABLE users(id int PRIMARY KEY); CREATE TABLE legacy_users(id int NOT NULL); ALTER TABLE legacy_users INHERIT users;", "INHERIT"},
		{"postgresql", "users", "CREATE TABLE users(id int PRIMARY KEY); CREATE SCHEMA archive; CREATE TABLE legacy(id int); ALTER TABLE legacy SET SCHEMA archive; CREATE TABLE legacy() INHERITS (users);", "INHERIT"},
		{"postgresql", "users", "CREATE TABLE users(id int PRIMARY KEY); CREATE SCHEMA s; CREATE TABLE s.legacy(id int); DROP SCHEMA s CASCADE; CREATE SCHEMA s; CREATE TABLE s.legacy() INHERITS (users);", "INHERIT"},
		{"postgresql", "users", "CREATE TABLE users(id int PRIMARY KEY); CREATE SCHEMA shop CREATE TABLE legacy() INHERITS (public.users);", "INHERIT"},
		{"postgresql", "users", "CREATE TABLE users(id int PRIMARY KEY); CREATE SCHEMA archive; CREATE TABLE legacy(id int); ALTER TABLE legacy SET SCHEMA archive; CREATE TABLE legacy(id int NOT NULL); ALTER TABLE legacy INHERIT users; ALTER TABLE legacy NO INHERIT users;", "INHERIT"},
		{"mysql", "users", "CREATE TABLE users(id int PRIMARY KEY); ALTER TABLE users DROP CONSTRAINT `PRIMARY`;", "no declared primary key"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(inferConfig, tc.engine, "true", tc.table, "", "{delete: {}}"))
			dir := filepath.Dir(path)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(tc.ddl), 0o600))
			err := runProject(t, path, "generate crud --dry-run")
			require.ErrorContains(t, err, tc.want, tc.ddl)
			require.ErrorContains(t, err, "tables."+tc.table+".infer_primary_key")
			require.NoDirExists(t, filepath.Join(dir, "queries"))
		})
	}
}
