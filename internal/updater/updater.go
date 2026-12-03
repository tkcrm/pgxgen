package updater

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tkcrm/pgxgen/internal/ver"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// CheckAndUpdate checks for a new version and updates if available.
func CheckAndUpdate(ctx context.Context, l logger.Logger, currentVersion string) error {
	if exe, err := os.Executable(); err == nil && isHomebrewInstall(exe) {
		return fmt.Errorf("pgxgen is installed with Homebrew (%s); update it with: brew upgrade pgxgen", exe)
	}

	if err := ver.CheckAndUpdateVersion(ctx, l, currentVersion); err != nil {
		return fmt.Errorf("check latest release version error: %w", err)
	}

	return nil
}

// isHomebrewInstall reports whether exe is a binary that Homebrew manages.
// Replacing it in place would leave Homebrew recording one version while
// another runs, and the next `brew upgrade` would overwrite it again.
func isHomebrewInstall(exe string) bool {
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return strings.Contains(filepath.ToSlash(exe), "/Cellar/pgxgen/")
}
