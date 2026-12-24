package watcher

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

const debounceDelay = 500 * time.Millisecond

type registrations struct {
	*fsnotify.Watcher
	inputs     watchInputs
	checkLinks <-chan time.Time
}

// Build a complete replacement before closing any existing registration.
// In particular, kqueue may still associate the old inode with a link name.
func (r *registrations) replace(inputs watchInputs) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	for _, dir := range slices.Sorted(maps.Keys(inputs)) {
		if err := w.Add(dir); err != nil {
			_ = w.Close()
			return fmt.Errorf("watch schema directory %q: %w", dir, err)
		}
	}
	if r.Watcher != nil {
		_ = r.Close()
	}
	r.Watcher, r.inputs = w, inputs
	// Some backends watch the target inode and never report replacement
	// of the link itself. Poll only while explicit links are configured.
	r.checkLinks = nil
	if inputs.hasLinks() {
		r.checkLinks = time.Tick(debounceDelay)
	}
	return nil
}

// Watch watches schema files and directories and regenerates on changes.
func Watch(ctx context.Context, l logger.Logger, cfg *config.V2Config, configPath string) error {
	inputs, err := resolveInputs(configPath, cfg.Schemas)
	if err != nil {
		return err
	}
	orch := codegen.NewOrchestrator(l, cfg, configPath)
	if err := orch.Validate(); err != nil {
		return err
	}

	var w registrations
	if err := w.replace(inputs); err != nil {
		return err
	}
	defer func() { _ = w.Close() }()
	for _, dir := range slices.Sorted(maps.Keys(inputs)) {
		l.Infof("watching %s", dir)
	}
	l.Info("watching for changes... (Ctrl+C to stop)")

	var debounceTimer *time.Timer
	defer func() {
		if debounceTimer != nil {
			debounceTimer.Stop()
		}
	}()

	for {
		var name string
		select {
		case <-ctx.Done():
			l.Info("watcher stopped")
			return nil
		case event, ok := <-w.Events:
			if !ok {
				return nil
			}
			if !w.inputs.relevant(event) {
				continue
			}
			name = event.Name
		case <-w.checkLinks:
			name = w.inputs.changedLink()
			if name == "" {
				continue
			}
		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			l.Infof("watcher error: %s", err)
			continue
		}

		if w.inputs.replaced(name) {
			next, err := resolveInputs(configPath, cfg.Schemas)
			if err == nil {
				err = w.replace(next)
			}
			if err != nil {
				l.Infof("cannot refresh schema watches: %s", err)
				continue
			}
		}
		if debounceTimer != nil {
			debounceTimer.Stop()
		}
		debounceTimer = time.AfterFunc(debounceDelay, func() {
			if ctx.Err() != nil {
				return
			}
			l.Infof("change detected: %s, regenerating...", filepath.Base(name))
			_, err := orch.Generate(ctx, codegen.GenerateOpts{})
			if err != nil {
				l.Infof("generate error: %s", err)
				return
			}
			l.Info("regeneration complete")
		})
	}
}
