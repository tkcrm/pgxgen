package ver

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
)

const checksumFile = "checksums.txt"

func (release *GithubLatestRelesaseResponse) assetURL(name string) (string, error) {
	var match *GithubAsset
	for i := range release.Assets {
		asset := &release.Assets[i]
		if asset.Name != name {
			continue
		}
		if match != nil {
			return "", fmt.Errorf("duplicate release asset %s", name)
		}
		match = asset
	}
	if match == nil || match.BrowserDownloadURL == "" {
		return "", fmt.Errorf("asset %s not found in release", name)
	}
	return match.BrowserDownloadURL, nil
}

// GoReleaser writes a lowercase SHA-256, two spaces and a plain asset name.
// Validate the whole file so a malformed second entry cannot be overlooked.
var checksumLine = regexp.MustCompile(`^[0-9a-f]{64}  [0-9A-Za-z._+-]+$`)

func (c *releaseClient) releaseChecksum(ctx context.Context, release *GithubLatestRelesaseResponse, name string) (string, error) {
	url, err := release.assetURL(checksumFile)
	if err != nil {
		return "", err
	}
	var data bytes.Buffer
	if err := c.fetch(ctx, url, &data, c.checksums); err != nil {
		return "", fmt.Errorf("download %s: %w", checksumFile, err)
	}
	digests := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSuffix(data.String(), "\n"), "\n") {
		if !checksumLine.MatchString(line) {
			return "", fmt.Errorf("malformed SHA-256 entry in %s", checksumFile)
		}
		sum, file, _ := strings.Cut(line, "  ")
		if _, found := digests[file]; found {
			return "", fmt.Errorf("duplicate checksum for %s in %s", file, checksumFile)
		}
		digests[file] = sum
	}
	if digests[name] == "" {
		return "", fmt.Errorf("no checksum for %s in %s", name, checksumFile)
	}
	return digests[name], nil
}
