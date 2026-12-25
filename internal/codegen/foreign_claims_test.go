package codegen

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestForeignClaimsWithoutCleanup(t *testing.T) {
	for _, tc := range []string{"existing", "edited", "missing", "parent", "child", "hard link", "symlink", "redirected", "missing case alias", "missing Unicode alias", "retired"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			root, path := setupTestProject(t)
			a, b := newTestConfig(false), newTestConfig(false)
			x, y := &a.Schemas[0], &b.Schemas[0]
			x.Defaults.Crud.AutoClean = true
			delete(x.Tables["users"].Crud.Methods, "delete")
			delete(y.Tables["users"].Crud.Methods, "get")
			x.Defaults.QueriesDirPrefix = "nested/q"
			y.Defaults.QueriesDirPrefix = "nested/q"
			other := filepath.Join(root, "other.yaml")
			inner := filepath.Join(root, "nested", "pgxgen.yaml")
			switch tc {
			case "missing Unicode alias":
				x.Defaults.QueriesDirPrefix = "café"
				y.Defaults.QueriesDirPrefix = "cafe\u0301"
			case "parent":
				other = inner
				y.SchemaDir = "../sql/migrations"
				y.Defaults.QueriesDirPrefix = "q"
			case "child":
				path = inner
				x.SchemaDir = "../sql/migrations"
				x.Defaults.QueriesDirPrefix = "q"
			}
			require.NoError(t, os.Mkdir(filepath.Join(root, "nested"), 0o700))
			owner := NewOrchestrator(logger.New(), a, path)
			_, err := owner.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			output := filepath.Join(root, "nested", "q", "users", "users_gen.sql")
			otherGen := NewOrchestrator(logger.New(), b, other)
			switch tc {
			case "edited":
				require.NoError(t, os.WriteFile(output, []byte("-- manual edit"), 0o600))
			case "missing", "parent", "child":
				require.NoError(t, os.Remove(output))
			case "hard link", "symlink":
				y.Defaults.QueriesDirPrefix = "alias"
				target := filepath.Join(root, "alias", "users", "users_gen.sql")
				require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
				link := os.Link
				if tc == "symlink" {
					link = os.Symlink
				}
				if err := link(output, target); err != nil {
					t.Skip(err)
				}
			case "redirected":
				require.NoError(t, os.Rename(output, output+".saved"))
				if err := os.Symlink(output+".saved", output); err != nil {
					t.Skip(err)
				}
			case "missing Unicode alias":
				parent := filepath.Join(root, x.Defaults.QueriesDirPrefix)
				a, err := os.Stat(parent)
				require.NoError(t, err)
				b, err := os.Stat(filepath.Join(root, y.Defaults.QueriesDirPrefix))
				if err != nil || !os.SameFile(a, b) {
					t.Skip("volume distinguishes Unicode spellings")
				}
				require.NoError(t, os.Remove(filepath.Join(parent, "users", "users_gen.sql")))
			case "missing case alias":
				if _, err := os.Stat(filepath.Join(root, "NESTED")); os.IsNotExist(err) {
					t.Skip("case-sensitive volume")
				}
				require.NoError(t, os.Remove(output))
				y.Defaults.QueriesDirPrefix = "NESTED/q"
			case "retired":
				delete(x.Tables, "users")
				_, err := owner.Generate(t.Context(), GenerateOpts{})
				require.NoError(t, err)
				_, err = otherGen.Generate(t.Context(), GenerateOpts{})
				require.NoError(t, err)
				require.Contains(t, projectTree(t, root)["nested/q/users/users_gen.sql"], "DeleteUser")
				require.NoFileExists(t, filepath.Join(root, ".pgxgen", manifestName("other.yaml")))
				return
			}
			before := projectTree(t, root)
			for _, opts := range []GenerateOpts{{DryRun: true}, {Targets: []string{"crud"}}, {}} {
				_, err := otherGen.Generate(t.Context(), opts)
				require.Equal(t, before, projectTree(t, root))
				require.ErrorContains(t, err, "already owned")
			}
			require.ErrorContains(t, otherGen.Validate(), "already owned")
			_, err = otherGen.Check(t.Context())
			require.ErrorContains(t, err, "already owned")
		})
	}
}

func TestForeignClaimsSQLCOutput(t *testing.T) {
	root, path := setupTestProject(t)
	a := newTestConfig(false)
	s := &a.Schemas[0]
	s.Tables = nil
	s.Defaults.Crud.AutoClean = true
	s.Models = &config.ModelsConfig{PackageName: "store", OutputDir: "store", OutputFileName: "read.sql.go"}
	_, err := NewOrchestrator(logger.New(), a, path).Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(root, "store", "read.sql.go")))
	b := newTestConfig(true)
	b.Schemas[0].Tables = nil
	b.Schemas[0].Defaults = &config.DefaultsConfig{QueriesDir: "queries", OutputDir: "store"}
	writeQuery(t, root, "queries/read.sql", "Read")
	o := NewOrchestrator(logger.New(), b, filepath.Join(root, "other.yaml"))
	before := projectTree(t, root)
	for _, dry := range []bool{true, false} {
		_, err := o.Generate(t.Context(), GenerateOpts{DryRun: dry})
		require.Equal(t, before, projectTree(t, root))
		require.ErrorContains(t, err, "already owned")
	}
}

func TestGeneratePartialRollback(t *testing.T) {
	root, o, s := cleanProject(t)
	s.CustomQueries = []config.CustomQueryConfig{{Name: "Read", Type: "many", SQL: "SELECT * FROM users;", OutputDir: "queries"}}
	opts := GenerateOpts{Targets: []string{"crud"}}
	before := projectTree(t, root)
	plan, err := o.prepare(t.Context(), opts)
	require.NoError(t, err)
	results, err := o.render(t.Context(), plan)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = applyResults(ctx, results, func(src, dst string) error {
		require.Equal(t, "custom_read_gen.sql", filepath.Base(dst))
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		cancel() // The manifest is the next replacement.
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, before, projectTree(t, root))
	_, err = o.Generate(t.Context(), opts)
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(root, "queries", "custom_read_gen.sql"))
}

func TestForeignClaimsManifest(t *testing.T) {
	root, owner, _ := cleanProject(t)
	name := manifestName(owner.configName)
	for _, configName := range []string{owner.configName, "second.yaml"} {
		t.Run(configName, func(t *testing.T) {
			cfg := newTestConfig(false)
			cfg.Schemas[0].Tables = nil
			cfg.Schemas[0].Models = &config.ModelsConfig{PackageName: "store", OutputDir: ".pgxgen", OutputFileName: name}
			o := NewOrchestrator(logger.New(), cfg, filepath.Join(root, configName))
			before := projectTree(t, root)
			want := "already owned"
			if configName == owner.configName {
				want = "auto_clean manifest"
			}
			require.ErrorContains(t, o.Validate(), want)
			for _, dry := range []bool{true, false} {
				_, err := o.Generate(t.Context(), GenerateOpts{Targets: []string{"models"}, DryRun: dry})
				require.Equal(t, before, projectTree(t, root))
				require.ErrorContains(t, err, want)
			}
		})
	}
}
