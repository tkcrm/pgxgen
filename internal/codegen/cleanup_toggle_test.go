package codegen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestAutoCleanToggle(t *testing.T) {
	root, o, s := cleanProject(t)
	history := ".pgxgen/" + manifestName(o.configName)
	before := projectTree(t, root)
	s.Defaults.Crud.AutoClean = false
	s.Tables["users"].Crud.Methods["get"] = &config.MethodConfig{}
	changes, err := checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Contains(t, changes, Drift{history, "modified"})
	previewAndGenerate(t, root, o)
	after := projectTree(t, root)
	require.NotEqual(t, before[history], after[history])
	require.Contains(t, after[usersSQL], queryFooter)
	require.Contains(t, after[usersGo], "GetUser(")
	for _, enabled := range []bool{false, true} {
		s.Defaults.Crud.AutoClean = enabled
		changes, err = checkReadOnly(t, root, o)
		require.NoError(t, err)
		require.Empty(t, changes)
		previewAndGenerate(t, root, o)
		require.Equal(t, after, projectTree(t, root))
	}
}

func TestAutoCleanDisabledTrackedEdits(t *testing.T) {
	for _, path := range []string{usersSQL, usersGo} {
		t.Run(path, func(t *testing.T) {
			root, o, s := cleanProject(t)
			s.Defaults.Crud.AutoClean = false
			require.NoError(t, os.WriteFile(filepath.Join(root, path), []byte("handwritten"), 0o600))
			changes, err := checkReadOnly(t, root, o)
			require.NoError(t, err)
			require.Equal(t, []Drift{{path, "modified"}}, changes)
			untouched := unchangedProject(t, root)
			_, err = o.Generate(t.Context(), GenerateOpts{DryRun: true})
			require.ErrorContains(t, err, "refusing to change modified")
			untouched()

			before := projectTree(t, root)
			_, err = o.Generate(t.Context(), GenerateOpts{})
			require.ErrorContains(t, err, "refusing to change modified")
			require.Equal(t, before, projectTree(t, root))
		})
	}
}

func TestAutoCleanDisabledPartial(t *testing.T) {
	root, o, s := cleanProject(t)
	before := projectTree(t, root)
	s.Defaults.Crud.AutoClean = false
	s.Tables["users"].Crud.Methods["get"] = &config.MethodConfig{}
	opts := GenerateOpts{Targets: []string{"crud"}}
	plan, err := o.prepare(t.Context(), opts)
	require.NoError(t, err)
	results, err := o.render(t.Context(), plan)
	require.NoError(t, err)
	err = applyResults(t.Context(), results, func(src, dst string) error {
		if filepath.Base(dst) == manifestName(o.configName) {
			return os.ErrPermission
		}
		return os.Rename(src, dst)
	})
	require.ErrorIs(t, err, os.ErrPermission)
	require.Equal(t, before, projectTree(t, root))

	_, err = o.Generate(t.Context(), opts)
	require.NoError(t, err)
	partial := projectTree(t, root)
	require.Contains(t, partial[usersSQL], "GetUser")
	require.Equal(t, before[usersGo], partial[usersGo])
	s.Defaults.Crud.AutoClean = true
	previewAndGenerate(t, root, o)
	require.Contains(t, projectTree(t, root)[usersGo], "GetUser(")
}

func TestAutoCleanDisabledMove(t *testing.T) {
	root, o, s := cleanProject(t)
	s.Defaults.Crud.AutoClean = false
	s.Defaults.QueriesDirPrefix = "newsql"
	s.Defaults.OutputDirPrefix = "newgo"
	before := projectTree(t, root)
	previewAndGenerate(t, root, o)
	after := projectTree(t, root)
	for path, data := range before {
		require.Equal(t, data, after[path], path)
	}
	require.Contains(t, after, "newsql/users/users_gen.sql")
	require.NotContains(t, after["newsql/users/users_gen.sql"], queryFooter)
	s.Defaults.Crud.AutoClean = true
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.ErrorContains(t, err, "untracked file")
	require.Equal(t, after, projectTree(t, root))
}
