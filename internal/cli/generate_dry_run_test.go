package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

// Exercise the CLI in a subprocess to capture file actions on stdout
// without redirecting the test runner's own output.
func TestGenerateDryRun(t *testing.T) {
	if target := os.Getenv("PGXGEN_TEST_PREVIEW"); target != "" {
		args := []string{"pgxgen", "generate"}
		if target != "default" {
			args = append(args, target)
		}
		err := cli.NewApp("test").Run(t.Context(), append(args, "--dry-run"))
		require.NoError(t, err)
		return
	}

	exe, err := os.Executable()
	require.NoError(t, err)
	const project = generateProject + "    sqlc: {keep_generated_config: true}\n"
	path := writeFilterProject(t, project)
	root := filepath.Dir(path)
	run := func(target string) (string, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^"+t.Name()+"$")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "PGXGEN_TEST_PREVIEW="+target)
		out, err := cmd.CombinedOutput()
		for _, dir := range []string{"queries", "store", ".pgxgen"} {
			require.NoDirExists(t, filepath.Join(root, dir))
		}
		return filepath.ToSlash(string(out)), err
	}

	for _, target := range []string{"default", "all"} {
		out, err := run(target)
		require.NoError(t, err, "%s", out)
		require.Contains(t, out, "+++ queries/users_gen.sql ")
		require.Contains(t, out, "+++ store/users_gen.sql.go ")
		require.Contains(t, out, "+++ .pgxgen/outputs-")
	}

	// Invalid custom SQL should stop the full preview before it
	// prints any actions. A partial CRUD preview does not compile SQL.
	require.NoError(t, os.WriteFile(path, []byte(project+`    custom_queries:
      - {name: Invalid, output_dir: queries, type: many, sql: SELECT missing FROM users}
`), 0o600))
	out, err := run("default")
	require.Error(t, err)
	require.Contains(t, out, "missing")
	require.NotContains(t, out, "+++ ")
	out, err = run("crud")
	require.NoError(t, err, "%s", out)
	require.Contains(t, out, "+++ queries/users_gen.sql ")
	require.NotContains(t, out, "store/")
}
