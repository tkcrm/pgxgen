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
	inputs watchInputs
	links  *time.Ticker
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
	if inputs.hasLinks() {
		r.links = time.NewTicker(debounceDelay)
	}
	return nil
}

func (r *registrations) Close() error {
	if r.links != nil {
		r.links.Stop()
		r.links = nil
	}
	return r.Watcher.Close()
}

func (r *registrations) checkLinks() <-chan time.Time {
	if r.links == nil {
		return nil
	}
	return r.links.C
}

// Watch watches schema files and directories and regenerates on changes.
func Watch(ctx context.Context, l logger.Logger, cfg *config.V2Config, configPath string) error {
	if ctx.Err() != nil {
		return nil
	}
	loadInputs := func() (watchInputs, error) { return resolveInputs(configPath, cfg.Schemas) }
	inputs, err := loadInputs()
	if err != nil {
		return err
	}
	orch := codegen.NewOrchestrator(l, cfg, configPath)
	err = orch.ValidateContext(ctx)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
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

	w.run(ctx, l, loadInputs, func(ctx context.Context) error {
		_, err := orch.Generate(ctx, codegen.GenerateOpts{})
		return err
	})
	l.Info("watcher stopped")
	return nil
}

// A pending sender can lose the select to generation completion or the
// debounce timer. Check the current buffer and one sender before starting.
// Bound the scan so a stream of ignored events cannot delay generation.
func (w *registrations) waitingChange() (name string, open bool) {
	for range len(w.Events) + 1 {
		select {
		case event, ok := <-w.Events:
			if !ok {
				return "", false
			}
			if w.inputs.relevant(event) {
				return event.Name, true
			}
		default:
			return "", true
		}
	}
	return "", true
}

// The event loop owns the timer and pending filename. Keep draining events
// during a run. Start the latest pending change once the quiet period has
// elapsed and the previous generation (including cleanup) has finished.
func (w *registrations) run(ctx context.Context, l logger.Logger, loadInputs func() (watchInputs, error), generate func(context.Context) error) {
	ctx, cancel := context.WithCancel(ctx)
	var timer *time.Timer
	var debounce <-chan time.Time
	var active <-chan struct{}
	var pending string
	defer func() {
		cancel()
		if timer != nil {
			timer.Stop()
		}
		if active != nil {
			<-active
		}
	}()

	start := func(name string) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			if ctx.Err() != nil {
				return
			}
			l.Infof("change detected: %s, regenerating...", filepath.Base(name))
			if err := generate(ctx); err != nil {
				l.Infof("generate error: %s", err)
				return
			}
			l.Info("regeneration complete")
		}()
		return done
	}

	for ctx.Err() == nil {
		var name string
		if pending != "" && debounce == nil && active == nil {
			var open bool
			name, open = w.waitingChange()
			if !open {
				return
			}
			if name == "" {
				active = start(pending)
				pending = ""
				continue
			}
		} else {
			select {
			case <-ctx.Done():
				return
			case <-active:
				active = nil
				continue
			case <-debounce:
				debounce = nil
				continue
			case event, ok := <-w.Events:
				if !ok {
					return
				}
				if !w.inputs.relevant(event) {
					continue
				}
				name = event.Name
			case <-w.checkLinks():
				name = w.inputs.changedLink()
				if name == "" {
					continue
				}
			case err, ok := <-w.Errors:
				if !ok {
					return
				}
				l.Infof("watcher error: %s", err)
				continue
			}
		}
		if w.inputs.replaced(name) {
			next, err := loadInputs()
			if err == nil {
				err = w.replace(next)
			}
			if err != nil {
				l.Infof("cannot refresh schema watches: %s", err)
				continue
			}
		}
		pending = name
		if timer == nil {
			timer = time.NewTimer(debounceDelay)
		} else {
			timer.Reset(debounceDelay)
		}
		debounce = timer.C
	}
}
