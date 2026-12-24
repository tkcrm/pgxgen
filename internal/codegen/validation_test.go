package codegen

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestSQLCOnlyRequiresSharedModelsDirectory(t *testing.T) {
	_, path := setupTestProject(t)
	cfg := newTestConfig(true)
	cfg.Schemas[0].Models = &config.ModelsConfig{PackageName: "models"}
	o := NewOrchestrator(logger.New(), cfg, path)
	_, err := o.Generate(t.Context(), GenerateOpts{Targets: []string{"sqlc"}, DryRun: true})
	require.ErrorContains(t, err, "models.output_dir")
	_, err = o.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}, DryRun: true})
	require.NoError(t, err)
}
