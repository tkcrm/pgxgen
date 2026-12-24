package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const postgresIndexReplay = `
CREATE TABLE users(tenant int NOT NULL, id int NOT NULL, name text);
CREATE UNIQUE INDEX user_key ON users(id);
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(id);
DROP INDEX user_key;
CREATE UNIQUE INDEX user_key ON users(tenant,id);
ALTER TABLE users ADD PRIMARY KEY USING INDEX user_key;`

func TestInferPrimaryKeyPostgresIndexReplay(t *testing.T) {
	path := writeFilterProject(t, `version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: schema.sql
    defaults: {queries_dir: queries, output_dir: store}
    sqlc: {}
    tables:
      users:
        infer_primary_key: true
        crud:
          methods:
            get: {}
            update: {}
            delete: {}
            find: {cursor: {columns: [tenant, id]}}
`)
	dir := filepath.Dir(path)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(postgresIndexReplay), 0o600))
	for _, command := range []string{"validate", "generate --dry-run", "generate"} {
		require.NoError(t, runProject(t, path, command))
	}
	b, err := os.ReadFile(filepath.Join(dir, "queries", "users_gen.sql"))
	require.NoError(t, err)
	for _, sql := range []string{
		"SELECT * FROM users WHERE tenant=$1 AND id=$2 LIMIT 1;",
		"UPDATE users\n\tSET name=$1\nWHERE tenant=$2 AND id=$3;",
		"DELETE FROM users WHERE tenant=$1 AND id=$2;",
		"SELECT * FROM users ORDER BY tenant DESC, id DESC LIMIT $1;",
		"SELECT * FROM users WHERE (tenant < $1 OR (tenant = $1 AND id < $2)) ORDER BY tenant DESC, id DESC LIMIT $3;",
	} {
		require.Contains(t, string(b), sql)
	}
	require.FileExists(t, filepath.Join(dir, "store", "users_gen.sql.go"))
}

func TestInferPrimaryKeyPostgresIndexPreflight(t *testing.T) {
	for _, tc := range []struct{ name, ddl, methods, want string }{
		{"short cursor", postgresIndexReplay, "{find: {cursor: {columns: [id]}}}", "primary key [tenant id]"},
		{"ambiguous", `
CREATE TABLE users(tenant int NOT NULL, id int NOT NULL);
CREATE UNIQUE INDEX user_key ON users(id);
CREATE UNIQUE INDEX user_key ON users(tenant,id);
ALTER TABLE users ADD PRIMARY KEY USING INDEX user_key;`, "{delete: {}}", "user_key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(inferConfig, "postgresql", "true", "users", "", tc.methods))
			dir := filepath.Dir(path)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(tc.ddl), 0o600))
			for _, command := range []string{"validate", "generate --dry-run", "generate"} {
				require.ErrorContains(t, runProject(t, path, command), tc.want)
				require.NoDirExists(t, filepath.Join(dir, "queries"))
			}
		})
	}
}
