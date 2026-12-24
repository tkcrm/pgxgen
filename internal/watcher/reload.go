package watcher

import (
	"context"
	"fmt"
	"os"

	"github.com/fsnotify/fsnotify"
	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// Register the configuration before reading it. Saves during validation
// stay queued on the candidate watcher, or on the old one if reload fails.
func (w *registrations) reload(ctx context.Context, l logger.Logger, path string) (*config.V2Config, *codegen.Orchestrator, error) {
	parents := make(watchInputs)
	if err := parents.addConfig(path); err != nil {
		return nil, nil, err
	}
	next, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if w.Watcher != next {
			_ = next.Close()
		}
	}()
	if err := register(next, parents, nil); err != nil {
		return nil, nil, err
	}
	// An editor or a link replacement can leave a non-file at this path.
	// Opening a FIFO here could block the event loop indefinitely.
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("expected a regular config file at %q", path)
	}
	cfg, err := config.LoadV2Config(path)
	if err != nil {
		return nil, nil, err
	}
	inputs, err := resolveInputs(path, cfg.Schemas)
	if err != nil {
		return nil, nil, err
	}
	orch := codegen.NewOrchestrator(l, cfg, path)
	if err := orch.ValidateContext(ctx); err != nil {
		return nil, nil, err
	}
	if err := register(next, inputs, parents); err != nil {
		return nil, nil, err
	}
	sources, err := sourcesFor(ctx, path, cfg)
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	w.sources = sources
	w.install(next, inputs)
	return cfg, orch, nil
}
