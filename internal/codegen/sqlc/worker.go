package sqlc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	sqlcpkg "github.com/sqlc-dev/sqlc/pkg/cli"
)

const (
	workerName = "pgxgen-embedded-sqlc-worker"
	workerFlag = "--pgxgen-internal-sqlc-generate"
)

// sqlc's generate command can call os.Exit on a compilation error. Run the
// embedded CLI in a child of this executable so the caller can always clean up.
// Only the parent supplies this private argv[0] and exact argument sequence.
func init() {
	if isSQLCWorker(os.Args) {
		os.Exit(sqlcpkg.Run([]string{"generate", "-f", os.Args[2]}))
	}
}

func isSQLCWorker(args []string) bool {
	if len(args) != 3 || args[0] != workerName || args[1] != workerFlag {
		return false
	}
	name := filepath.Base(args[2])
	return filepath.Base(filepath.Dir(args[2])) == ".pgxgen" &&
		strings.HasPrefix(name, "sqlc-run-") && strings.HasSuffix(name, ".yaml")
}

func runSQLC(ctx context.Context, path string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate pgxgen executable: %w", err)
	}
	cmd := exec.CommandContext(ctx, exe, workerFlag, path)
	cmd.Args[0] = workerName
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("sqlc generate: %w", err)
	}
	return nil
}
