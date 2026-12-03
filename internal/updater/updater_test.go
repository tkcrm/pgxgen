package updater

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsHomebrewInstall(t *testing.T) {
	tests := []struct {
		name string
		exe  string
		want bool
	}{
		{name: "apple silicon cellar", exe: "/opt/homebrew/Cellar/pgxgen/0.5.12/bin/pgxgen", want: true},
		{name: "intel cellar", exe: "/usr/local/Cellar/pgxgen/0.5.12/bin/pgxgen", want: true},
		{name: "linuxbrew cellar", exe: "/home/linuxbrew/.linuxbrew/Cellar/pgxgen/0.5.12/bin/pgxgen", want: true},
		{name: "go install", exe: "/Users/me/go/bin/pgxgen", want: false},
		{name: "install script", exe: "/usr/local/bin/pgxgen", want: false},
		{name: "another formula", exe: "/opt/homebrew/Cellar/other/1.0/bin/pgxgen", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isHomebrewInstall(tt.exe))
		})
	}
}

// Homebrew runs pgxgen through a symlink in <prefix>/bin, which must still be
// recognized as a Homebrew install.
func TestIsHomebrewInstall_Symlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Cellar", "pgxgen", "0.5.12", "bin", "pgxgen")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
	require.NoError(t, os.WriteFile(target, nil, 0o755))

	link := filepath.Join(dir, "bin", "pgxgen")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.Symlink(target, link))

	assert.True(t, isHomebrewInstall(link))
}
