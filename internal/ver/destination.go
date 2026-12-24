package ver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Keep the launch path to detect a link being retargeted during a download.
// Only the resolved path is used for staging and replacement.
type executableTarget struct {
	launch string
	path   string
	info   os.FileInfo
}

func resolveExecutable(launch string) (executableTarget, error) {
	if !filepath.IsAbs(launch) {
		return executableTarget{}, fmt.Errorf("expected an absolute executable path, got %q", launch)
	}
	path, err := filepath.EvalSymlinks(launch)
	if err != nil {
		return executableTarget{}, fmt.Errorf("resolve executable %q: %w", launch, err)
	}
	if isHomebrewInstall(launch) || isHomebrewInstall(path) {
		return executableTarget{}, fmt.Errorf("pgxgen is installed with Homebrew (%s), update it with: brew upgrade pgxgen", path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return executableTarget{}, err
	}
	if !info.Mode().IsRegular() {
		return executableTarget{}, fmt.Errorf("executable %q is not a regular file", path)
	}
	return executableTarget{launch: launch, path: path, info: info}, nil
}

func isHomebrewInstall(path string) bool {
	return strings.Contains(strings.ToLower(filepath.ToSlash(path)), "/cellar/pgxgen/")
}

func (t executableTarget) check() error {
	current, err := resolveExecutable(t.launch)
	if err != nil {
		return err
	}
	if current.path != t.path || !os.SameFile(t.info, current.info) ||
		t.info.Mode() != current.info.Mode() || t.info.Size() != current.info.Size() ||
		!t.info.ModTime().Equal(current.info.ModTime()) {
		return fmt.Errorf("executable %q changed during update", t.path)
	}
	return nil
}

// GoReleaser chooses the archive member independently of the local filename.
func releaseBinaryName(platform string) string {
	if platform == "windows" {
		return "pgxgen.exe"
	}
	return "pgxgen"
}
