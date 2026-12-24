package ver

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestReadRelease(t *testing.T) {
	release, err := readRelease(strings.NewReader(`{
        "tag_name": "v0.5.13",
        "published_at": "2026-12-24T09:00:00Z",
        "assets": [{"name":"pgxgen.tar.gz","browser_download_url":"https://example.org/pgxgen.tar.gz"}],
        "other": true
    }`))
	require.NoError(t, err)
	require.Equal(t, "v0.5.13", release.TagName)
	require.Equal(t, time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC), release.PublishedAt)
	require.Equal(t, []GithubAsset{{Name: "pgxgen.tar.gz", BrowserDownloadURL: "https://example.org/pgxgen.tar.gz"}}, release.Assets)

	release, err = readRelease(strings.NewReader(`{"TAG_NAME":"v1.0.0","assets":null}`))
	require.NoError(t, err)
	require.Equal(t, "v1.0.0", release.TagName)
	require.Nil(t, release.Assets)

	for _, data := range []string{"", `{"tag_name":`, `{} {}`, `{"published_at":"invalid"}`} {
		_, err := readRelease(strings.NewReader(data))
		require.Error(t, err, "input %q", data)
	}
}

func TestInstallRelease(t *testing.T) {
	const dirName = "pgxgen_v1.0.0"
	binaryName := "pgxgen"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}

	// Build a release archive with the same directory layout as GoReleaser.
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, dirName), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, dirName, binaryName), []byte("new"), 0o600))
	archive, err := exec.CommandContext(t.Context(), "tar", "-czf", "-", "-C", root, dirName).Output()
	require.NoError(t, err)

	install := func(t *testing.T, tmpDir string, body []byte, want string) error {
		t.Helper()
		installDir := t.TempDir()
		t.Setenv("TMPDIR", tmpDir)
		exe := filepath.Join(installDir, binaryName)
		require.NoError(t, os.WriteFile(exe, []byte("old"), 0o755))

		server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(body)
		}))
		client := newReleaseClient()
		client.client = server.Client()
		target, err := resolveExecutable(exe)
		require.NoError(t, err)
		installErr := client.installRelease(t.Context(), target, dirName, server.URL, fmt.Sprintf("%x", sha256.Sum256(body)))

		got, err := os.ReadFile(exe)
		require.NoError(t, err)
		require.Equal(t, want, string(got), "install error: %v", installErr)
		if runtime.GOOS != "windows" {
			info, err := os.Stat(exe)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o755), info.Mode().Perm())
		}
		entries, err := os.ReadDir(installDir)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		require.Equal(t, binaryName, entries[0].Name())
		return installErr
	}

	t.Run("unavailable system temp directory", func(t *testing.T) {
		require.NoError(t, install(t, filepath.Join(root, "missing"), archive, "new"))
	})

	if runtime.GOOS == "linux" {
		t.Run("system temp on tmpfs", func(t *testing.T) {
			require.NoError(t, install(t, "/dev/shm", archive, "new"))
		})
	}

	t.Run("preserve executable on extraction failure", func(t *testing.T) {
		require.ErrorContains(t, install(t, t.TempDir(), []byte("broken archive"), "old"), "failed to extract")
	})
}

func TestInstallReleaseRequiresInstallDirBeforeDownload(t *testing.T) {
	server := httptest.NewTestServer(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected download")
	}))
	client := newReleaseClient()
	client.client = server.Client()
	client.latestURL = server.URL
	client.executable = func() (string, error) { return filepath.Join(t.TempDir(), "missing", "pgxgen"), nil }
	err := client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0")
	require.ErrorIs(t, err, os.ErrNotExist)
}
