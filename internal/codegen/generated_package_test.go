package codegen

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGeneratedPackageDeclarations(t *testing.T) {
	for _, tc := range []struct{ name, table, rename, conflict string }{
		{"column names", "column_names", "", "ColumnName"},
		{"table names", "table_names", "", "TableName"},
		{"renamed conflict", "users", "user: ColumnName", "ColumnName"},
		{"renamed model", "column_names", "column_name: ColumnRecord", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, _, o := queryProject(t, fmt.Sprintf(`    defaults: {queries_dir: queries, output_dir: store, constants: {include_column_names: true}}
    tables:
      %s: {primary_column: id, crud: {methods: {get: {}}}}
    sqlc: {overrides: {rename: {%s}}}
`, tc.table, tc.rename))
			ddl := "CREATE TABLE " + tc.table + "(id INTEGER PRIMARY KEY, name TEXT NOT NULL);"
			require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "001_init.sql"), []byte(ddl), 0o600))
			if tc.conflict == "" {
				stableQueries(t, root, o)
				return
			}
			before := projectTree(t, root)
			for _, dry := range []bool{true, false} {
				_, err := o.Generate(t.Context(), GenerateOpts{DryRun: dry})
				require.ErrorContains(t, err, tc.conflict)
				require.ErrorContains(t, err, "constants_gen.go")
				require.ErrorContains(t, err, "models.go")
				require.Equal(t, before, projectTree(t, root))
			}
		})
	}
	t.Run("separate packages", func(t *testing.T) {
		root, _, o := queryProject(t, `    models: {output_dir: models, package_name: models, sql_package: database/sql}
    sqlc:
      overrides: {rename: {user: ColumnName}}
    tables:
      users: {queries_dir: list.sql, output_dir: names, constants: {include_column_names: true}}
`)
		writeQuery(t, root, "list.sql", "ListUsers")
		tree := stableQueries(t, root, o)
		require.Contains(t, tree["models/models.go"], "type ColumnName struct")
		require.Contains(t, tree["names/constants_gen.go"], "type ColumnName string")
	})
}

func TestExplainSharedModelDeclarations(t *testing.T) {
	root, _, o := queryProject(t, `    models: {output_dir: domain, package_name: domain, sql_package: database/sql}
    defaults: {output_dir: domain, constants: {include_column_names: true}}
    tables: {column_names: {}}
`)
	require.NoError(t, os.Remove(filepath.Join(root, "go.mod")))
	ddl := "CREATE TABLE column_names(id INTEGER PRIMARY KEY);"
	require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "001_init.sql"), []byte(ddl), 0o600))
	untouched := unchangedProject(t, root)
	_, err := o.Explain(t.Context(), "main.column_names")
	require.ErrorContains(t, err, "ColumnName")
	require.ErrorContains(t, err, "constants_gen.go")
	require.ErrorContains(t, err, "models.go")
	untouched()
}

func TestQueryOutputRootPackage(t *testing.T) {
	for _, tc := range []struct{ dir, existing, want string }{
		{"rootpkg", "", "rootpkg"},
		{"project-name", "store", "store"},
		{"rootpkg", "linked", "linked"},
		{"project-name", "", ""},
		{"type", "", ""},
		{"_", "", ""},
	} {
		t.Run(tc.dir+"/"+tc.existing, func(t *testing.T) {
			body := `    sqlc: {packages: [{queries: [list.sql], output_dir: .}]}
`
			if tc.existing != "" {
				body += `    tables:
      users: {queries_dir: list.sql, output_dir: ., constants: {include_column_names: true}}
`
			}
			tmp, _, o := queryProject(t, body)
			root := filepath.Join(t.TempDir(), tc.dir)
			require.NoError(t, os.CopyFS(root, os.DirFS(tmp)))
			o = NewOrchestrator(o.logger, o.cfg, filepath.Join(root, "pgxgen.yaml"))
			writeQuery(t, root, "list.sql", "ListUsers")
			if tc.existing == "linked" {
				file := filepath.Join(filepath.Dir(root), "handwritten.go")
				require.NoError(t, os.WriteFile(file, []byte("package linked\n"), 0o600))
				if err := os.Symlink(file, filepath.Join(root, "handwritten.go")); err != nil {
					t.Skip(err)
				}
			} else if tc.existing != "" {
				require.NoError(t, os.WriteFile(filepath.Join(root, "batch.go"), []byte("package "+tc.existing+"\n"), 0o600))
			}
			if tc.want == "" {
				require.ErrorContains(t, o.Validate(), "invalid package name")
				return
			}
			tree := stableQueries(t, root, o)
			require.Contains(t, tree["list.sql.go"], "package "+tc.want+"\n")
			if tc.existing != "" {
				require.Contains(t, tree["constants_gen.go"], "package "+tc.want+"\n")
			}
		})
	}
}

func TestExistingGeneratedDeclarations(t *testing.T) {
	for _, first := range []string{"constants", "sqlc", "retired constants"} {
		t.Run(first, func(t *testing.T) {
			root, s, o := queryProject(t, `    defaults: {queries_dir: queries, output_dir: store, crud: {auto_clean: true}, constants: {include_column_names: true}}
    tables:
      column_names: {primary_column: id, crud: {methods: {get: {}}}}
    sqlc: {}
`)
			require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "001_init.sql"), []byte("CREATE TABLE column_names(id INTEGER PRIMARY KEY,name TEXT NOT NULL);"), 0o600))
			targets := []string{"crud", "constants"}
			if first == "sqlc" {
				targets = []string{"crud", "sqlc"}
			}
			_, err := o.Generate(t.Context(), GenerateOpts{Targets: targets})
			require.NoError(t, err)
			if first == "retired constants" {
				s.Defaults.Constants = nil
				tree := stableQueries(t, root, o)
				require.NotContains(t, tree, "store/constants_gen.go")
				return
			}
			before := projectTree(t, root)
			opts := []GenerateOpts{{Targets: []string{"sqlc"}}}
			if first == "sqlc" {
				opts = []GenerateOpts{{Targets: []string{"constants"}}, {Targets: []string{"constants"}, DryRun: true}, {}}
			}
			for _, opt := range opts {
				_, err = o.Generate(t.Context(), opt)
				require.ErrorContains(t, err, "ColumnName")
				require.Equal(t, before, projectTree(t, root))
			}
		})
	}
}

func TestPreviewReplacedDeclarations(t *testing.T) {
	root, s, o := queryProject(t, `    sqlc: {overrides: {rename: {user: ColumnName}}}
    defaults: {queries_dir: list.sql, output_dir: store, constants: {include_column_names: true}}
    tables: {users: {}}
`)
	writeQuery(t, root, "list.sql", "ListUsers")
	_, err := o.Generate(t.Context(), GenerateOpts{Targets: []string{"sqlc"}})
	require.NoError(t, err)
	s.Sqlc.Overrides.Rename["user"] = "ColumnRecord"
	before := projectTree(t, root)
	_, err = o.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.NoError(t, err)
	require.Equal(t, before, projectTree(t, root))
	tree := stableQueries(t, root, o)
	require.Contains(t, tree["store/models.go"], "type ColumnRecord struct")
}
