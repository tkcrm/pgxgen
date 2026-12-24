package codegen_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestQuotedCRUDPackage(t *testing.T) {
	for _, tc := range []struct{ dialect, quote, modelName string }{
		{"postgresql", `"`, "TitleCase"},
		{"mysql", "`", "Titlecase"},
		{"sqlite", `"`, "TitleCase"},
	} {
		t.Run(tc.dialect, func(t *testing.T) {
			root := t.TempDir()
			read := func(name string) string {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(root, name))
				require.NoError(t, err)
				return string(data)
			}
			quoted := func(name string) string { return tc.quote + name + tc.quote }
			ddl := "CREATE TABLE " + quoted("order") + " (id INTEGER PRIMARY KEY, " + quoted("select") + " TEXT, " + quoted("TitleCase") + " TEXT);"
			if tc.dialect == "mysql" {
				ddl = "CREATE TABLE `order` (id INTEGER PRIMARY KEY, choice TEXT, title TEXT);" +
					"ALTER TABLE `order` RENAME COLUMN choice TO `select`;" +
					"ALTER TABLE `order` CHANGE COLUMN title `TitleCase` TEXT;"
			}
			require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte(ddl), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/shop\n\ngo 1.27.0\n"), 0o600))
			schema := config.SchemaConfig{
				Name: "main", Engine: tc.dialect, SchemaDir: "schema.sql",
				Models:   &config.ModelsConfig{PackageName: "models", OutputDir: "models", SqlPackage: "database/sql"},
				Defaults: &config.DefaultsConfig{QueriesDir: "queries", OutputDir: "store", Constants: &config.ConstantsDefaultsConfig{IncludeColumnNames: true}},
				Sqlc:     &config.SqlcConfig{Defaults: &config.SqlcDefaultsConfig{SqlPackage: "database/sql"}},
				Tables: map[string]config.TableConfig{
					"order": {PrimaryColumn: "id", Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
						"create": {SkipColumns: []string{"id"}},
						"get":    {},
						"update": {SkipColumns: []string{"id"}},
						"delete": {},
						"find":   {Where: map[string]config.WhereParamConfig{"select": {}}, Order: &config.OrderConfig{By: "TitleCase"}},
					}}},
				},
			}
			cfg := &config.V2Config{Version: "2", Schemas: []config.SchemaConfig{schema}}
			orch := codegen.NewOrchestrator(logger.New(), cfg, filepath.Join(root, "pgxgen.yaml"))
			_, err := orch.Generate(t.Context(), codegen.GenerateOpts{})
			require.NoError(t, err)
			sql := read("queries/order_gen.sql")
			require.Contains(t, sql, "INSERT INTO "+quoted("order")+" ("+quoted("select")+", "+quoted("TitleCase")+")")
			require.Contains(t, sql, "ORDER BY "+quoted("TitleCase")+" DESC")
			require.Contains(t, read("store/order_gen.sql.go"), "func (q *Queries) GetOrder")
			require.Contains(t, read("models/models.go"), tc.modelName)
			constants := read("store/constants_gen.go")
			require.Contains(t, constants, `"order"`)
			require.Contains(t, constants, `"select"`)
			require.Contains(t, constants, "ColumnOrder"+tc.modelName)
			cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}

func TestCRUDMySQLColumnSpelling(t *testing.T) {
	root := t.TempDir()
	const ddl = "CREATE TABLE users (`UserID` INT PRIMARY KEY, `SoftDelete` DATETIME, `Display Name` TEXT);"
	require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte(ddl), 0o600))
	table := config.TableConfig{
		PrimaryColumn: "userid", SoftDelete: &config.SoftDeleteConfig{Column: "softdelete"},
		Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
			"update": {SkipColumns: []string{"userid", "softdelete"}, ColumnValues: map[string]string{"display name": "'updated'"}},
			"find":   {Where: map[string]config.WhereParamConfig{"users.display name": {}}, Order: &config.OrderConfig{By: "userid"}},
			"delete": {},
		}},
	}
	schema := config.SchemaConfig{Name: "main", Engine: "mysql", SchemaDir: "schema.sql", Defaults: &config.DefaultsConfig{QueriesDir: "queries"}, Tables: map[string]config.TableConfig{"users": table}}
	cfg := &config.V2Config{Version: "2", Schemas: []config.SchemaConfig{schema}}
	orch := codegen.NewOrchestrator(logger.New(), cfg, filepath.Join(root, "pgxgen.yaml"))
	require.NoError(t, orch.Validate())
	_, err := orch.Generate(t.Context(), codegen.GenerateOpts{})
	require.NoError(t, err)
	sql, err := os.ReadFile(filepath.Join(root, "queries", "users_gen.sql"))
	require.NoError(t, err)
	require.Contains(t, string(sql), "SET `Display Name`='updated'\nWHERE `UserID`=?")
	require.Contains(t, string(sql), "WHERE users.`Display Name`=? AND `SoftDelete` IS NULL ORDER BY `UserID` DESC")
	require.Contains(t, string(sql), "SET `SoftDelete` = NOW()")
}
