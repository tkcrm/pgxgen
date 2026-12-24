package updater

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestCheckAndUpdateCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := CheckAndUpdate(ctx, logger.New(), "v0.9.0")
	require.ErrorIs(t, err, context.Canceled)
}
