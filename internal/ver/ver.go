package ver

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tkcrm/pgxgen/pkg/logger"
	"golang.org/x/mod/semver"
)

type limits struct {
	bytes   int64
	timeout time.Duration
}

type releaseClient struct {
	client                        *http.Client
	latestURL                     string
	executable                    func() (string, error)
	metadata, archive, extraction limits
}

func newReleaseClient() *releaseClient {
	return &releaseClient{
		client:     &http.Client{},
		latestURL:  "https://api.github.com/repos/tkcrm/pgxgen/releases/latest",
		executable: os.Executable,
		metadata:   limits{bytes: 4 << 20, timeout: 5 * time.Second},
		archive:    limits{bytes: 128 << 20, timeout: 2 * time.Minute},
		extraction: limits{bytes: 512 << 20, timeout: 30 * time.Second},
	}
}

// CheckAndUpdateVersion checks the version and updates the binary if necessary.
func CheckAndUpdateVersion(ctx context.Context, l logger.Logger, currentVersion string) error {
	return newReleaseClient().checkAndUpdateVersion(ctx, l, currentVersion)
}

func (c *releaseClient) checkAndUpdateVersion(ctx context.Context, l logger.Logger, currentVersion string) error {
	l.Infof("Checking for new version (current: %s)", currentVersion)
	var metadata bytes.Buffer
	if err := c.fetch(ctx, c.latestURL, &metadata, c.metadata); err != nil {
		return fmt.Errorf("failed to get latest release: %w", err)
	}
	latestRelease, err := readRelease(&metadata)
	if err != nil {
		return fmt.Errorf("decode latest release: %w", err)
	}

	l.Infof("Latest release: %s (published at %s, %d assets)", latestRelease.TagName, latestRelease.PublishedAt.Format(time.RFC3339), len(latestRelease.Assets))

	// Compare versions using semver
	if !semver.IsValid(currentVersion) || !semver.IsValid(latestRelease.TagName) {
		return fmt.Errorf("invalid version format: current=%s, latest=%s", currentVersion, latestRelease.TagName)
	}

	cmpResult := semver.Compare(currentVersion, latestRelease.TagName)

	if cmpResult > 0 {
		l.Infof("Current version %s is ahead of latest release %s, skipping update", currentVersion, latestRelease.TagName)
		return nil
	}

	if cmpResult == 0 {
		l.Info("Current version matches latest release, no update needed")
		return nil
	}

	l.Infof("New version available: %s -> %s, starting update", currentVersion, latestRelease.TagName)

	// Get path to current executable
	exePath, err := c.executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}

	// Get installation directory
	installDir := filepath.Dir(exePath)

	// Determine platform and architecture
	platform := runtime.GOOS
	arch := runtime.GOARCH

	// Form asset name
	dirName := fmt.Sprintf("pgxgen_v%s_%s_%s", strings.TrimPrefix(latestRelease.TagName, "v"), platform, arch)
	assetName := dirName + ".tar.gz"

	// Get download URL from release assets
	var downloadURL string
	for _, asset := range latestRelease.Assets {
		if assetName == asset.Name {
			downloadURL = asset.BrowserDownloadURL
			break
		}
	}

	if downloadURL == "" {
		return fmt.Errorf("asset %s not found in release", assetName)
	}

	l.Infof("Found asset download URL: %s", downloadURL)
	l.Info("Downloading archive...")

	if err := c.installRelease(ctx, installDir, dirName, downloadURL); err != nil {
		return err
	}

	l.Infof("Update complete: %s -> %s", currentVersion, latestRelease.TagName)
	return nil
}

func (c *releaseClient) fetch(ctx context.Context, url string, dst io.Writer, bound limits) error {
	ctx, cancel := context.WithTimeout(ctx, bound.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	if resp.ContentLength > bound.bytes {
		return fmt.Errorf("response exceeds %d bytes", bound.bytes)
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, bound.bytes+1))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if n > bound.bytes {
		return fmt.Errorf("response exceeds %d bytes", bound.bytes)
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		return io.ErrUnexpectedEOF
	}
	return ctx.Err()
}

func (c *releaseClient) installRelease(ctx context.Context, installDir, dirName, downloadURL string) error {
	// Stage beside the executable so the final rename stays on one filesystem.
	tempDir, err := os.MkdirTemp(installDir, ".pgxgen-update-*")
	if err != nil {
		return fmt.Errorf("failed to create update directory in %s: %w", installDir, err)
	}
	defer func() { _ = os.RemoveAll(tempDir) }()

	archivePath := filepath.Join(tempDir, "release.tar.gz")
	err = writeFile(archivePath, func(w io.Writer) error { return c.fetch(ctx, downloadURL, w, c.archive) })
	if err != nil {
		return fmt.Errorf("failed to download archive: %w", err)
	}

	binaryName := "pgxgen"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	newBinaryPath := filepath.Join(tempDir, binaryName)
	if err := extractBinary(ctx, archivePath, dirName+"/"+binaryName, newBinaryPath, c.extraction); err != nil {
		return fmt.Errorf("failed to extract tar.gz archive: %w", err)
	}
	if err := os.Chmod(newBinaryPath, 0o755); err != nil {
		return fmt.Errorf("failed to make binary executable: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(newBinaryPath, filepath.Join(installDir, binaryName)); err != nil {
		return fmt.Errorf("failed to replace binary: %w", err)
	}
	return nil
}

func readRelease(r io.Reader) (GithubLatestRelesaseResponse, error) {
	var release GithubLatestRelesaseResponse
	err := json.UnmarshalRead(r, &release, json.MatchCaseInsensitiveNames(true))
	return release, err
}
