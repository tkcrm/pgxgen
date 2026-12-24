package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

func TestMySQLPrimarySharedModels(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	write("go.mod", "module example.org/shop\n\ngo 1.27.0\n")
	write("schema.sql", `
CREATE TABLE users(id BIGINT, name TEXT, PRIMARY KEY(id));
CREATE TABLE peers(id BIGINT PRIMARY KEY, name TEXT);
CREATE TABLE shops(id BIGINT UNSIGNED NOT NULL, name TEXT, PRIMARY KEY(id));
CREATE TABLE items(tenant INT UNSIGNED, id BIGINT UNSIGNED, name VARCHAR(24) UNIQUE, PRIMARY KEY(id,tenant));
`)
	write("pgxgen.yaml", `version: "2"
schemas:
  - name: main
    engine: mysql
    schema_dir: schema.sql
    models: {output_dir: models, package_name: models, sql_package: database/sql}
    sqlc: {defaults: {sql_package: database/sql}}
    defaults: {queries_dir: queries, output_dir: store}
    tables:
      users: {primary_column: id, crud: {methods: {get: {}}}}
      peers: {primary_column: id, crud: {methods: {get: {}}}}
      shops: {primary_column: id, crud: {methods: {get: {}}}}
      items: {primary_column: id, crud: {methods: {get: {where: {tenant: {}}}}}}
`)
	require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", filepath.Join(dir, "pgxgen.yaml"), "generate"}))
	write("types.go", `package shop

import (
    "context"
    "database/sql"
    "example.org/shop/models"
    "example.org/shop/store"
)

var (
    _ int64 = models.User{}.ID
    _ int64 = models.Peer{}.ID
    _ uint64 = models.Item{}.ID
    _ uint32 = models.Item{}.Tenant
    _ sql.NullString = models.Item{}.Name
    _ func(*store.Queries,context.Context,sql.NullInt64)(models.User,error) = (*store.Queries).GetUser
    _ func(*store.Queries,context.Context,int64)(models.Peer,error) = (*store.Queries).GetPeer
    _ func(*store.Queries,context.Context,uint64)(models.Shop,error) = (*store.Queries).GetShop
    _ func(*store.Queries,context.Context,store.GetItemParams)(models.Item,error) = (*store.Queries).GetItem
)
`)
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
}
