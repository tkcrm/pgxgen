package codegen_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestSharedQualifiedColumnOverrides(t *testing.T) {
	root := t.TempDir()
	write := func(path, data string) {
		t.Helper()
		file := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
		require.NoError(t, os.WriteFile(file, []byte(data), 0o600))
	}
	write("go.mod", "module example.org/shop\n\ngo 1.27.0\n")
	write("pgxgen.yaml", `version: "2"
schemas:
  - name: app
    engine: postgresql
    schema_dir: schema.sql
    models: {output_dir: models, package_name: models, sql_package: database/sql}
    sqlc:
      defaults: {sql_package: database/sql}
      overrides:
        columns:
          - {column: users.id, go_type: uint16, go_struct_tag: 'scope:"fallback"'}
          - {column: public.users.id, go_type: int32, go_struct_tag: 'scope:"public"'}
          - {column: shop.users.id, go_type: uint64, go_struct_tag: 'scope:"shop"'}
          - {column: shop.roster.id, go_type: uint32, go_struct_tag: 'scope:"view"'}
    defaults: {queries_dir: queries, output_dir: store}
    tables: {users: {}}
`)
	write("schema.sql", `
CREATE SCHEMA shop;
CREATE SCHEMA logs;
CREATE TABLE users(id bigint PRIMARY KEY, label text NOT NULL, extra int);
CREATE TABLE shop.users(id bigint PRIMARY KEY, label text NOT NULL, extra int);
CREATE TABLE logs.users(id bigint PRIMARY KEY, label text NOT NULL, extra int);
CREATE VIEW shop.roster AS SELECT * FROM shop.users;
`)
	write("queries/get.sql", `
-- name: PublicID :one
SELECT id FROM public.users WHERE id = $1;
-- name: ShopID :one
SELECT id FROM shop.users WHERE id = $1;
-- name: LogsID :one
SELECT id FROM logs.users WHERE id = $1;
-- name: ShopFields :one
SELECT id, label FROM shop.users WHERE id = $1;
-- name: PublicFields :one
SELECT id, label FROM users WHERE id = $1;
-- name: ViewID :one
SELECT id FROM shop.roster WHERE id = $1;
`)
	write("store/compat.go", `package store
import (
    "context"
    "example.org/shop/models"
)
func assertTypes(ctx context.Context,q *Queries,public models.User, shop models.ShopUser, logs models.LogsUser, view models.ShopRoster) {
    var p int32 = public.ID
    var s uint64 = shop.ID
    var l int64 = logs.ID
    var v uint32 = view.ID
    p,_ = q.PublicID(ctx,p)
    s,_ = q.ShopID(ctx,s)
    l,_ = q.LogsID(ctx,l)
    v,_ = q.ViewID(ctx,v)
}
`)
	path := filepath.Join(root, "pgxgen.yaml")
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	for range 2 {
		checkQualifiedProject(t, root, cfg, path)
		slices.Reverse(cfg.Schemas[0].Sqlc.Overrides.Columns)
	}
}

func checkQualifiedProject(t *testing.T, root string, cfg *config.V2Config, path string) {
	t.Helper()
	orch := codegen.NewOrchestrator(logger.New(), cfg, path)
	_, err := orch.Generate(t.Context(), codegen.GenerateOpts{})
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	for _, path := range []string{"models/models.go", "store/get.sql.go"} {
		data, err := os.ReadFile(filepath.Join(root, path))
		require.NoError(t, err)
		require.Contains(t, string(data), `scope:"shop"`)
		require.Contains(t, string(data), `scope:"public"`)
		require.NotContains(t, string(data), `scope:"fallback"`)
	}
}
