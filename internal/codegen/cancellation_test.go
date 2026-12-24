package codegen

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// Use the existing debug boundaries to cancel at a deterministic stage.
type cancelLog struct {
	logger.Logger
	at     string
	cancel context.CancelFunc
	later  []string
}

func (l *cancelLog) Infof(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if l.cancel == nil {
		l.later = append(l.later, line)
	} else if strings.Contains(line, l.at) {
		l.cancel()
		l.cancel = nil
	}
}

func TestCancelBetweenStages(t *testing.T) {
	for _, at := range []string{"parse schema", "generating for schema", "generate crud:", "generate custom queries:"} {
		t.Run(at, func(t *testing.T) {
			root, path := setupTestProject(t)
			cfg := newTestConfig(false)
			cfg.Schemas[0].CustomQueries = []config.CustomQueryConfig{{
				Name: "Lookup", Type: "many", OutputDir: "queries", SQL: "SELECT id FROM users;",
			}}
			cfg.Schemas[0].Models = &config.ModelsConfig{OutputDir: "models", PackageName: "models"}
			if at == "parse schema" {
				cfg.Schemas = append(cfg.Schemas, config.SchemaConfig{Name: "later", Engine: "sqlite", SchemaDir: "missing.sql"})
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			log := &cancelLog{Logger: logger.New(), at: at, cancel: cancel}
			orch := NewOrchestrator(log, cfg, path)
			before := projectTree(t, root)
			_, err := orch.Generate(ctx, GenerateOpts{Debug: true})
			require.ErrorIs(t, err, context.Canceled)
			require.Empty(t, log.later)
			require.Equal(t, before, projectTree(t, root))
		})
	}
}

func TestCancelAutoCleanBetweenStages(t *testing.T) {
	root, o, s := cleanProject(t)
	before := projectTree(t, root)
	// Both the old SQL and Go files are obsolete on the next successful run.
	s.Defaults.QueriesDirPrefix = "newsql"
	s.Defaults.OutputDirPrefix = "newgo"
	for _, tc := range []struct {
		at  string
		dry bool
	}{
		{at: "generate crud:"},
		{at: "rendered in", dry: true},
		{at: "sqlc generate:"},
	} {
		t.Run(tc.at, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			log := &cancelLog{Logger: logger.New(), at: tc.at, cancel: cancel}
			o.logger = log
			_, err := o.Generate(ctx, GenerateOpts{Debug: true, DryRun: tc.dry})
			require.ErrorIs(t, err, context.Canceled)
			require.Empty(t, log.later)
			require.Equal(t, before, projectTree(t, root))
		})
	}
}
