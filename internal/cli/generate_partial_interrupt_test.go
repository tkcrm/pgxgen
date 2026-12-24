//go:build unix

package cli_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

func TestGeneratePartialInterrupt(t *testing.T) {
	if os.Getenv("PGXGEN_TEST_PARTIAL") == "child" {
		err := cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "generate", "crud"})
		require.ErrorIs(t, err, context.Canceled)
		return
	}
	var project strings.Builder
	project.WriteString(generateProject + "    custom_queries:\n")
	for i := range 350 {
		fmt.Fprintf(&project, "      - {name: Load%d, type: one, output_dir: queries, sql: SELECT 1}\n", i)
	}
	path := writeFilterProject(t, project.String())
	root := filepath.Dir(path)
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^"+t.Name()+"$")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PGXGEN_TEST_PARTIAL=child")
	require.NoError(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(root, "queries", "users_gen.sql"))
		return err == nil
	}, 10*time.Second, time.Millisecond)
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	require.NoError(t, cmd.Wait())
	files, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, files, 2, "rollback must remove all output and scratch directories")
	require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "generate", "crud"}))
	files, err = os.ReadDir(filepath.Join(root, "queries"))
	require.NoError(t, err)
	require.Len(t, files, 351)
}
