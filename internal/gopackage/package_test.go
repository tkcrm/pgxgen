package gopackage

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildContext(t *testing.T) {
	for _, flags := range []string{
		"-tags=custom,api",
		"-tags=old --tags=custom,api",
		"'-tags=custom api'",
		"-tags=custom,api \"-ldflags=-s -tags=other\"",
	} {
		ctx, err := buildContext(flags)
		require.NoError(t, err)
		require.Equal(t, []string{"custom", "api"}, ctx.BuildTags)
	}
	_, err := buildContext("'-tags=foo bar")
	require.ErrorContains(t, err, "GOFLAGS")
}
