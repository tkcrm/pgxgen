package ver

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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
