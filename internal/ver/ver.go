package ver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	client                                   *http.Client
	latestURL                                string
	executable                               func() (string, error)
	rename                                   func(string, string) error
	platform, arch                           string
	metadata, checksums, archive, extraction limits
}

func newReleaseClient() *releaseClient {
	return &releaseClient{
		client:     &http.Client{},
		latestURL:  "https://api.github.com/repos/tkcrm/pgxgen/releases/latest",
		executable: os.Executable,
		rename:     os.Rename,
		platform:   runtime.GOOS,
		arch:       runtime.GOARCH,
		metadata:   limits{bytes: 4 << 20, timeout: 5 * time.Second},
		checksums:  limits{bytes: 64 << 10, timeout: 15 * time.Second},
		archive:    limits{bytes: 128 << 20, timeout: 2 * time.Minute},
		extraction: limits{bytes: 512 << 20, timeout: 30 * time.Second},
	}
}

// CheckAndUpdateVersion checks the version and updates the binary if necessary.
func CheckAndUpdateVersion(ctx context.Context, l logger.Logger, currentVersion string) error {
	return newReleaseClient().checkAndUpdateVersion(ctx, l, currentVersion)
}

func (c *releaseClient) checkAndUpdateVersion(ctx context.Context, l logger.Logger, currentVersion string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	launch, err := c.executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}
	target, err := resolveExecutable(launch)
	if err != nil {
		return err
	}
	l.Infof("Checking for new version (current: %s, executable: %s)", currentVersion, target.path)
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

	// Form asset name
	dirName := fmt.Sprintf("pgxgen_v%s_%s_%s", strings.TrimPrefix(latestRelease.TagName, "v"), c.platform, c.arch)
	assetName := dirName + ".tar.gz"

	downloadURL, err := latestRelease.assetURL(assetName)
	if err != nil {
		return err
	}
	checksum, err := c.releaseChecksum(ctx, &latestRelease, assetName)
	if err != nil {
		return fmt.Errorf("verify %s: %w", assetName, err)
	}

	l.Infof("Found asset download URL: %s", downloadURL)
	l.Info("Downloading archive...")

	if err := c.installRelease(ctx, target, dirName, downloadURL, checksum); err != nil {
		return fmt.Errorf("update %q: %w", target.path, err)
	}

	l.Infof("Update complete: %s -> %s (%s)", currentVersion, latestRelease.TagName, target.path)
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

func (c *releaseClient) installRelease(ctx context.Context, target executableTarget, dirName, downloadURL, checksum string) error {
	if err := target.check(); err != nil {
		return err
	}
	stage, err := newUpdateStage(filepath.Dir(target.path))
	if err != nil {
		return err
	}
	defer stage.cleanup()

	binaryName := releaseBinaryName(c.platform)
	err = stage.writeFile("release.tar.gz", func(archive *os.File) error {
		hash := sha256.New()
		if err := c.fetch(ctx, downloadURL, io.MultiWriter(archive, hash), c.archive); err != nil {
			return fmt.Errorf("failed to download archive: %w", err)
		}
		if hex.EncodeToString(hash.Sum(nil)) != checksum {
			return fmt.Errorf("SHA-256 mismatch for %s.tar.gz against %s", dirName, checksumFile)
		}
		if _, err := archive.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return stage.writeFile(binaryName, func(binary *os.File) error {
			if err := extractBinary(ctx, archive, dirName+"/"+binaryName, binary, c.extraction); err != nil {
				return fmt.Errorf("failed to extract tar.gz archive: %w", err)
			}
			if err := binary.Chmod(0o755); err != nil {
				return fmt.Errorf("failed to make binary executable: %w", err)
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	if err := stage.check(); err != nil {
		return err
	}
	if err := target.check(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.rename(filepath.Join(stage.dir, binaryName), target.path); err != nil {
		return fmt.Errorf("failed to replace binary: %w", err)
	}
	return nil
}

func readRelease(r io.Reader) (GithubLatestRelesaseResponse, error) {
	var release GithubLatestRelesaseResponse
	err := json.UnmarshalRead(r, &release, json.MatchCaseInsensitiveNames(true))
	return release, err
}
