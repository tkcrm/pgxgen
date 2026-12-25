package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func queryProject(t *testing.T, body string) (string, *config.SchemaConfig, *Orchestrator) {
	t.Helper()
	return queryProjectFor(t, "sqlite", body)
}

func queryProjectFor(t *testing.T, engine, body string) (string, *config.SchemaConfig, *Orchestrator) {
	t.Helper()
	root, path := setupTestProject(t)
	ddl := "CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT NOT NULL, name TEXT NOT NULL);"
	require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "001_init.sql"), []byte(ddl), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/demo\n\ngo 1.27.0\n"), 0o600))
	prefix := `version: "2"
schemas:
  - name: main
    engine: ` + engine + `
    schema_dir: sql/migrations
`
	require.NoError(t, os.WriteFile(path, []byte(prefix+body), 0o600))
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	return root, &cfg.Schemas[0], NewOrchestrator(logger.New(), cfg, path)
}

func TestQueryOnlyProject(t *testing.T) {
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			root, _, o := queryProjectFor(t, engine, `    defaults: {queries_dir: queries, output_dir: store}
    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
    custom_queries:
      - {name: GetNames, type: many, output_dir: queries, sql: SELECT name FROM users;}
`)
			before := projectTree(t, root)
			require.NoError(t, o.Validate())
			require.Equal(t, before, projectTree(t, root))
			previewAndGenerate(t, root, o)
			tree := projectTree(t, root)
			require.Contains(t, tree["queries/custom_getnames_gen.sql"], "GetNames")
			require.Contains(t, tree["store/querier.go"], "GetNames(")
			require.Contains(t, tree["store/custom_getnames_gen.sql.go"], "GetNames(")
			require.NoError(t, os.WriteFile(filepath.Join(root, "caller.go"), []byte(`package demo
import (
    "context"
    "example.org/demo/store"
)
func Names(ctx context.Context, q store.Querier) ([]string, error) {
    return q.GetNames(ctx)
}
`), 0o600))
			buildQueries(t, root)
		})
	}
}

func buildQueries(t *testing.T, root string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
}

func writeQuery(t *testing.T, root, file, name string) {
	t.Helper()
	path := filepath.Join(root, file)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("-- name: "+name+" :many\nSELECT * FROM users;\n"), 0o600))
}

func stableQueries(t *testing.T, root string, o *Orchestrator) map[string]string {
	t.Helper()
	require.NoError(t, o.Validate())
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	before := projectTree(t, root)
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.Equal(t, before, projectTree(t, root))
	changes, err := checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Empty(t, changes)
	buildQueries(t, root)
	return before
}

func TestHandwrittenQueryPackages(t *testing.T) {
	root, _, o := queryProject(t, `    models: {output_dir: models, package_name: models, sql_package: database/sql}
    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
      packages:
        - queries: [sql/a, sql/b/*.sql, sql/a/read.sql]
          output_dir: store
        - queries: [sql/c]
          output_dir: reports
`)
	writeQuery(t, root, "sql/a/read.sql", "ListUsers")
	writeQuery(t, root, "sql/b/other.sql", "OtherUsers")
	writeQuery(t, root, "sql/c/report.sql", "ListUsers")
	tree := stableQueries(t, root, o)
	require.Contains(t, tree["store/querier.go"], "ListUsers(")
	require.Contains(t, tree["store/querier.go"], "OtherUsers(")
	require.NotContains(t, tree, "store/models.go")
	require.Contains(t, tree["store/read.sql.go"], "example.org/demo/models")
	require.Contains(t, tree["reports/querier.go"], "ListUsers(")
	require.NotContains(t, tree["reports/querier.go"], "OtherUsers(")
}

func TestMixedQueryPackages(t *testing.T) {
	root, schema, o := queryProject(t, `    defaults: {crud: {auto_clean: true}}
    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
      packages:
        - {queries: [manual, generated/custom_*.sql], output_dir: store}
        - {queries: [other], output_dir: reports}
    tables:
      users:
        queries_dir: generated
        output_dir: store
        primary_column: id
        crud: {methods: {get: {}}}
    custom_queries:
      - {name: GetNames, type: many, output_dir: generated, sql: SELECT name FROM users;}
      - {name: GetEmails, type: many, output_dir: other, sql: SELECT email FROM users;}
`)
	writeQuery(t, root, "manual/read.sql", "Manual")
	tree := stableQueries(t, root, o)
	store := tree["store/querier.go"]
	for _, name := range []string{"Manual(", "GetUser(", "GetNames("} {
		require.Contains(t, store, name)
	}
	require.NotContains(t, store, "GetEmails(")
	require.Contains(t, tree["reports/querier.go"], "GetEmails(")

	delete(schema.Tables["users"].Crud.Methods, "get")
	schema.CustomQueries = nil
	changes, err := checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Contains(t, changes, Drift{"store/users_gen.sql.go", "obsolete"})
	require.Contains(t, changes, Drift{"store/custom_getnames_gen.sql.go", "obsolete"})
	_, err = o.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.NoError(t, err)
	require.Equal(t, tree, projectTree(t, root))
	after := stableQueries(t, root, o)
	require.Contains(t, after["store/querier.go"], "Manual(")
	require.Equal(t, tree["manual/read.sql"], after["manual/read.sql"])
	for _, path := range []string{"generated/users_gen.sql", "store/users_gen.sql.go", "generated/custom_getnames_gen.sql", "store/custom_getnames_gen.sql.go", "other/custom_getemails_gen.sql", "reports/querier.go"} {
		require.NotContains(t, after, path)
	}
}

func TestInferredCustomSource(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"defaults", "    defaults: {output_dir: store}\n"},
		{"table", "    tables: {users: {queries_dir: manual, output_dir: store, sqlc: {query_parameter_limit: 0}}}\n"},
		{"package", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.body + `    custom_queries:
      - {name: GetNames, type: many, output_dir: extra, sql: SELECT name FROM users;}
    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
`
			if tc.name == "package" {
				body += "      packages: [{queries: [manual], output_dir: store, query_parameter_limit: 2}]\n"
			}
			root, _, o := queryProject(t, body)
			writeQuery(t, root, "manual/find.sql", "Find")
			writeQuery(t, root, "extra/neighbor.sql", "Neighbor")
			tree := stableQueries(t, root, o)
			require.Contains(t, tree["store/querier.go"], "GetNames(")
			require.NotContains(t, tree["store/querier.go"], "Neighbor(")
			if tc.name != "defaults" {
				require.Contains(t, tree["store/querier.go"], "Find(")
			}
		})
	}
}

func TestQueryPackageErrors(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"no destination", "    sqlc: {}", "no Go output_dir"},
		{"ambiguous", "    sqlc: {packages: [{queries: [manual], output_dir: store}, {queries: [other], output_dir: reports}]}", "ambiguous destination"},
		{"overlap", "    sqlc: {packages: [{queries: [manual, custom], output_dir: store}, {queries: [manual/*.sql], output_dir: reports}]}", "conflicting destinations"},
		{"overlap planned", "    sqlc: {packages: [{queries: [custom], output_dir: store}, {queries: [custom/*.sql], output_dir: reports}]}", "conflicting destinations"},
		{"defaults", "    defaults: {queries_dir: manual}\n    sqlc: {}", "defaults.output_dir"},
		{"missing", "    sqlc: {packages: [{queries: [empty], output_dir: store}]}", "no SQL queries"},
		{"empty sources", "    sqlc: {packages: [{queries: [], output_dir: store}]}", "sqlc.packages[0].queries"},
		{"blank source", "    sqlc: {packages: [{queries: [' '], output_dir: store}]}", "sqlc.packages[0].queries[0]"},
		{"blank destination", "    sqlc: {packages: [{queries: [manual], output_dir: ' '}]}", "sqlc.packages[0].output_dir"},
		{"negative limit", "    sqlc: {packages: [{queries: [manual], output_dir: store, query_parameter_limit: -1}]}", "query_parameter_limit"},
		{"conflict", "    tables: {users: {queries_dir: manual, output_dir: store}}\n    sqlc: {packages: [{queries: [other], output_dir: ./store, query_parameter_limit: 0}]}", "conflicting query_parameter_limit"},
		{"models", "    models: {output_dir: store, package_name: store}\n    sqlc: {packages: [{queries: [manual], output_dir: ./store}]}", "models.output_dir"},
		{"duplicate", "    sqlc: {packages: [{queries: [manual, other], output_dir: store}]}", "conflicting queries"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, _, o := queryProject(t, tc.body+`
    custom_queries:
      - {name: GetNames, type: many, output_dir: custom, sql: SELECT name FROM users;}
`)
			writeQuery(t, root, "manual/a.sql", "Read")
			writeQuery(t, root, "other/b.sql", "Read")
			before := projectTree(t, root)
			if tc.name != "duplicate" {
				require.ErrorContains(t, o.Validate(), tc.want)
			}
			_, err := o.Generate(t.Context(), GenerateOpts{})
			require.ErrorContains(t, err, tc.want)
			require.Equal(t, before, projectTree(t, root))
			_, err = o.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
			require.NoError(t, err)
			require.Contains(t, projectTree(t, root)["custom/custom_getnames_gen.sql"], "GetNames")
		})
	}
}

func TestPackageAliasesDuringPartialCleanup(t *testing.T) {
	for _, source := range []string{"package", "defaults"} {
		t.Run(source, func(t *testing.T) {
			root, o, s := cleanProject(t)
			delete(s.Tables, "users")
			if source == "package" {
				s.Sqlc.Packages = []config.SqlcPackageConfig{{Queries: []string{"incoming/*.sql"}, OutputDir: "store"}}
			} else {
				s.Defaults.QueriesDir, s.Defaults.OutputDir = "incoming", "store"
			}
			require.NoError(t, os.Mkdir(filepath.Join(root, "incoming"), 0o700))
			require.NoError(t, os.Link(filepath.Join(root, usersSQL), filepath.Join(root, "incoming", "manual.sql")))
			before := projectTree(t, root)
			_, err := o.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
			require.ErrorContains(t, err, "manual.sql")
			require.Equal(t, before, projectTree(t, root))
		})
	}
}

func TestQueryPackageRepeatedBasename(t *testing.T) {
	root, _, o := queryProject(t, `    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
      packages:
        - {queries: [sql/a,sql/b], output_dir: store}
`)
	writeQuery(t, root, "sql/a/read.sql", "FindUsers")
	writeQuery(t, root, "sql/b/read.sql", "FindOthers")
	tree := stableQueries(t, root, o)
	require.Contains(t, tree["store/querier.go"], "FindUsers(")
	require.Contains(t, tree["store/querier.go"], "FindOthers(")
}

func TestFixedDefaultQuerySource(t *testing.T) {
	for _, state := range []string{"absent", "empty", "handwritten"} {
		t.Run(state, func(t *testing.T) {
			root, schema, o := queryProject(t, `    defaults: {queries_dir: q, output_dir: store, crud: {auto_clean: true}}
    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
    custom_queries:
      - {name: GetNames, type: many, output_dir: different, sql: SELECT name FROM users;}
`)
			switch state {
			case "empty":
				require.NoError(t, os.Mkdir(filepath.Join(root, "q"), 0o700))
			case "handwritten":
				writeQuery(t, root, "q/read.sql", "Read")
			}
			writeQuery(t, root, "different/ignored.sql", "Ignored")
			tree := stableQueries(t, root, o)
			require.Contains(t, tree["store/querier.go"], "GetNames(")
			require.NotContains(t, tree["store/querier.go"], "Ignored(")
			schema.CustomQueries = nil
			after := stableQueries(t, root, o)
			require.NotContains(t, after, "different/custom_getnames_gen.sql")
			require.NotContains(t, after, "store/custom_getnames_gen.sql.go")
			if state == "handwritten" {
				require.Contains(t, tree["store/querier.go"], "Read(")
				require.Contains(t, after["store/querier.go"], "Read(")
			} else {
				require.NotContains(t, after, "store/querier.go")
			}
		})
	}
}

func TestCustomSQLOnly(t *testing.T) {
	root, _, o := queryProject(t, `    custom_queries:
      - {name: GetNames, type: many, output_dir: queries, sql: SELECT name FROM users;}
`)
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	tree := projectTree(t, root)
	require.Contains(t, tree["queries/custom_getnames_gen.sql"], "GetNames")
	require.NotContains(t, tree, ".pgxgen/")
}

func TestTableOnlyCustomSource(t *testing.T) {
	root, _, o := queryProject(t, `    defaults: {queries_dir_prefix: sql, output_dir_prefix: repos}
    sqlc: {defaults: {sql_package: database/sql, emit_interface: true}}
    custom_queries:
      - {name: GetNames, type: many, table: users, sql: SELECT name FROM users;}
`)
	tree := stableQueries(t, root, o)
	require.Contains(t, tree["sql/users/custom_getnames_gen.sql"], "GetNames")
	require.Contains(t, tree["repos/users/querier.go"], "GetNames(")
}

func TestLiteralCustomPath(t *testing.T) {
	for _, neighbor := range []bool{false, true} {
		root, _, o := queryProject(t, `    defaults: {output_dir: store}
    sqlc: {defaults: {sql_package: database/sql, emit_interface: true}}
    custom_queries:
      - {name: GetNames, type: many, output_dir: 'q/[abc]', sql: SELECT name FROM users;}
`)
		if neighbor {
			writeQuery(t, root, "q/a/custom_getnames_gen.sql", "Other")
		}
		tree := stableQueries(t, root, o)
		require.Contains(t, tree["store/querier.go"], "GetNames(")
		require.NotContains(t, tree["store/querier.go"], "Other(")
	}
}

func TestPackageFilenameCase(t *testing.T) {
	for _, tc := range []struct{ name, settings string }{
		{"defaults", "    defaults: {queries_dir: Q, output_dir: store}\n    sqlc: {}"},
		{"cleanup", "    defaults: {queries_dir: Q, output_dir: store, crud: {auto_clean: true}}\n    sqlc: {}"},
		{"two packages", "    sqlc: {packages: [{queries: [Q], output_dir: store}, {queries: [manual], output_dir: reports}]}"},
		{"glob", "    sqlc: {packages: [{queries: [Q/*.sql], output_dir: store}, {queries: [manual], output_dir: reports}]}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, schema, o := queryProject(t, tc.settings+`
    custom_queries:
      - {name: GetNames, type: many, output_dir: q, sql: SELECT name FROM users;}
`)
			writeQuery(t, root, "manual/read.sql", "Read")
			require.NoError(t, os.Mkdir(filepath.Join(root, "Q"), 0o700))
			if _, err := os.Stat(filepath.Join(root, "q")); os.IsNotExist(err) {
				require.NoError(t, os.Mkdir(filepath.Join(root, "q"), 0o700))
				if tc.name != "defaults" && tc.name != "cleanup" {
					require.ErrorContains(t, o.Validate(), "ambiguous")
					return
				}
			}
			tree := stableQueries(t, root, o)
			require.Contains(t, tree["store/custom_getnames_gen.sql.go"], "GetNames(")
			if tc.name == "cleanup" {
				schema.CustomQueries = nil
				_, err := o.Generate(t.Context(), GenerateOpts{})
				require.NoError(t, err)
				require.NoFileExists(t, filepath.Join(root, "store", "custom_getnames_gen.sql.go"))
			}
		})
	}
}

func TestPackageHardLinks(t *testing.T) {
	root, s, o := queryProject(t, `    sqlc:
      packages:
        - {queries: [q/a.sql], output_dir: store}
        - {queries: [q/b.sql], output_dir: reports}
`)
	writeQuery(t, root, "q/a.sql", "Read")
	require.NoError(t, os.Link(filepath.Join(root, "q", "a.sql"), filepath.Join(root, "q", "b.sql")))
	require.ErrorContains(t, o.Validate(), "conflicting destinations")
	s.Sqlc.Packages[1].OutputDir = "store"
	tree := stableQueries(t, root, o)
	require.Contains(t, tree["store/a.sql.go"], "Read(")
	require.NotContains(t, tree, "store/b.sql.go")
}

func TestUnusedPackageDefaults(t *testing.T) {
	const body = `    models: {output_dir: models, package_name: models, sql_package: database/sql}
    defaults: {queries_dir: q, output_dir: store}
    sqlc: {defaults: {sql_package: database/sql}}
`
	for _, tc := range []string{"missing", "empty", "later"} {
		t.Run(tc, func(t *testing.T) {
			cfg := body
			if tc == "later" {
				cfg += `  - name: source
    engine: sqlite
    schema_dir: sql/migrations
    custom_queries:
      - {name: GetNames, type: many, output_dir: q, sql: SELECT name FROM users;}
`
			}
			root, _, o := queryProject(t, cfg)
			if tc == "later" {
				tree := stableQueries(t, root, o)
				require.Contains(t, tree["store/custom_getnames_gen.sql.go"], "GetNames(")
				return
			}
			require.NoError(t, os.Remove(filepath.Join(root, "go.mod")))
			if tc == "empty" {
				require.NoError(t, os.Mkdir(filepath.Join(root, "q"), 0o700))
			}
			require.NoError(t, o.Validate())
			for _, dry := range []bool{true, false} {
				_, err := o.Generate(t.Context(), GenerateOpts{DryRun: dry})
				require.NoError(t, err)
			}
			require.NoDirExists(t, filepath.Join(root, "store"))
		})
	}
}

func TestPackageNullSource(t *testing.T) {
	root, path := setupTestProject(t)
	writeQuery(t, root, "q/read.sql", "Read")
	require.NoError(t, os.WriteFile(path, []byte(`version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: sql/migrations
    sqlc: {packages: [{queries: [q,null], output_dir: store}]}
`), 0o600))
	_, err := config.LoadV2Config(path)
	require.ErrorContains(t, err, "queries[1]")
}

func TestCustomQueryHardLink(t *testing.T) {
	root, _, o := queryProject(t, `    sqlc:
      packages:
        - {queries: [manual/read.sql], output_dir: store}
    custom_queries:
      - {name: GetNames, type: many, output_dir: q, sql: SELECT name FROM users;}
`)
	writeQuery(t, root, "manual/read.sql", "Read")
	require.NoError(t, os.Mkdir(filepath.Join(root, "q"), 0o700))
	require.NoError(t, os.Link(filepath.Join(root, "manual", "read.sql"), filepath.Join(root, "q", "custom_getnames_gen.sql")))
	before := projectTree(t, root)
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.ErrorContains(t, err, "same file")
	require.Equal(t, before, projectTree(t, root))
}

func TestBackslashCustomPath(t *testing.T) {
	if filepath.Separator == '\\' {
		t.Skip("backslash is a directory separator")
	}
	for _, dir := range []string{`q\foo`, `q\[abc]`, `q\foo?*`} {
		t.Run(dir, func(t *testing.T) {
			root, _, o := queryProject(t, `    defaults: {output_dir: store}
    sqlc: {defaults: {sql_package: database/sql, emit_interface: true}}
    custom_queries:
      - {name: GetNames, type: many, output_dir: '`+dir+`', sql: SELECT name FROM users;}
`)
			writeQuery(t, root, "qfoo/custom_getnames_gen.sql", "Other")
			tree := stableQueries(t, root, o)
			require.Contains(t, tree["store/querier.go"], "GetNames(")
			require.NotContains(t, tree["store/querier.go"], "Other(")
		})
	}
}

func TestImplicitPackageGlobRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project[1]")
	writeQuery(t, root, "q/read.sql", "Wanted")
	require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte(testSchemaSQL), 0o600))
	cfg := &config.V2Config{Version: "2", Schemas: []config.SchemaConfig{{
		Name: "main", Engine: "sqlite", SchemaDir: "schema.sql", Defaults: &config.DefaultsConfig{QueriesDir: "q", OutputDir: "store"}, Sqlc: &config.SqlcConfig{},
	}}}
	o := NewOrchestrator(logger.New(), cfg, filepath.Join(root, "pgxgen.yaml"))
	require.ErrorContains(t, o.Validate(), "glob")
	_, err := checkReadOnly(t, root, o)
	require.ErrorContains(t, err, "glob")
}

func TestPackageAbsolutePaths(t *testing.T) {
	root, s, o := queryProject(t, `    defaults: {queries_dir: generated, output_dir: store, crud: {infer_primary_key: true}}
    sqlc:
      packages: [{queries: [manual], output_dir: store}]
      defaults: {sql_package: database/sql, emit_interface: true}
    tables:
      users: {crud: {methods: {get: {}}}}
`)
	s.Sqlc.Packages[0].Queries[0] = filepath.Join(root, "manual")
	s.Sqlc.Packages[0].OutputDir = filepath.Join(root, "store")
	s.SchemaDir = filepath.Join(root, "sql", "migrations")
	writeQuery(t, root, "manual/extra.sql", "Read")
	tree := stableQueries(t, root, o)
	require.Contains(t, tree["generated/users_gen.sql"], "WHERE id=?")
	require.Contains(t, tree["store/querier.go"], "Read(")
	require.Contains(t, tree["store/querier.go"], "GetUser(")
}

func TestUnsafeQueryFilenames(t *testing.T) {
	reject := func(t *testing.T, root string, o *Orchestrator, want ...string) {
		t.Helper()
		untouched := unchangedProject(t, root)
		check := func(err error) {
			t.Helper()
			for _, fragment := range want {
				require.ErrorContains(t, err, fragment)
			}
			untouched()
		}
		check(o.Validate())
		for _, dry := range []bool{true, false} {
			results, err := o.Generate(t.Context(), GenerateOpts{DryRun: dry})
			check(err)
			require.Empty(t, results)
		}
		_, err := o.Check(t.Context())
		check(err)
	}

	t.Run("CRUD", func(t *testing.T) {
		root, _, o := queryProject(t, `    sqlc: {defaults: {emit_interface: true}, keep_generated_config: true}
    defaults: {queries_dir: queries, output_dir: store, crud: {auto_clean: true}}
    tables:
      _users: {primary_column: id, crud: {methods: {get: {}}}}
`)
		ddl := "CREATE TABLE _users (id INTEGER PRIMARY KEY, name TEXT NOT NULL);"
		require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "001_init.sql"), []byte(ddl), 0o600))
		reject(t, root, o, "_users_gen.sql", "Go ignores")

		// SQL-only generation has no Go filename constraints.
		_, err := o.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(root, "queries", "_users_gen.sql"))
	})

	t.Run("handwritten", func(t *testing.T) {
		root, _, o := queryProject(t, `    sqlc: {packages: [{queries: [a], output_dir: store}]}
`)
		writeQuery(t, root, "a/_users.sql", "ListUsers")
		reject(t, root, o, "_users.sql", "Go ignores")
	})

	t.Run("case collision", func(t *testing.T) {
		root, _, o := queryProject(t, `    sqlc: {packages: [{queries: [a, b], output_dir: store}]}
`)
		writeQuery(t, root, "a/users.sql", "ListUsers")
		writeQuery(t, root, "b/Users.sql", "ReadUsers")
		reject(t, root, o, "users.sql", "Users.sql", "differ only in case")
	})
}

func TestQueryFilenameCaseAcrossPackages(t *testing.T) {
	root, _, o := queryProject(t, `    sqlc:
      defaults: {emit_interface: true}
      packages:
        - {queries: [a], output_dir: store}
        - {queries: [b], output_dir: reports}
`)
	writeQuery(t, root, "a/users.sql", "ListUsers")
	writeQuery(t, root, "b/Users.sql", "ReadUsers")
	tree := stableQueries(t, root, o)
	require.Contains(t, tree["store/users.sql.go"], "ListUsers(")
	require.Contains(t, tree["reports/Users.sql.go"], "ReadUsers(")
}
