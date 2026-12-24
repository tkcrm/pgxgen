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
	inputs  watchInputs
	sources *projectSources
	poll    *time.Ticker
	written generatedSQL // worker writes, event loop reads after completion
}

// Build a complete replacement before closing any existing registration.
// In particular, kqueue may still associate the old inode with a link name.
func (r *registrations) replace(inputs watchInputs) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	if err := register(w, inputs, nil); err != nil {
		_ = w.Close()
		return err
	}
	r.install(w, inputs)
	return nil
}

func register(w *fsnotify.Watcher, inputs, existing watchInputs) error {
	for _, dir := range slices.Sorted(maps.Keys(inputs)) {
		// A missing migration directory is polled until it reappears.
		if d := inputs[dir]; len(d.roots) > 0 && !d.migrations && len(d.files) == 0 {
			continue
		}
		if existing[dir] == nil {
			if err := w.Add(dir); err != nil {
				return fmt.Errorf("watch directory %q: %w", dir, err)
			}
		}
	}
	return nil
}

func (r *registrations) install(w *fsnotify.Watcher, inputs watchInputs) {
	if r.Watcher != nil {
		_ = r.Close()
	}
	r.Watcher, r.inputs = w, inputs
	if r.sources != nil {
		r.watchDirs(nil)
	}
	// Some backends watch the target inode and never report replacement
	// of the watched directory or link. Also check for newly available query inputs.
	if inputs.needsPoll() || r.sources != nil {
		r.poll = time.NewTicker(debounceDelay)
	}
}

func (r *registrations) Close() error {
	if r.poll != nil {
		r.poll.Stop()
		r.poll = nil
	}
	return r.Watcher.Close()
}

func (r *registrations) pollInputs() <-chan time.Time {
	if r.poll == nil {
		return nil
	}
	return r.poll.C
}

// Watch regenerates when the configuration or an active project input changes.
func Watch(ctx context.Context, l logger.Logger, cfg *config.V2Config, configPath string) error {
	if ctx.Err() != nil {
		return nil
	}
	inputs, err := resolveInputs(configPath, cfg.Schemas)
	if err != nil {
		return err
	}
	var w registrations
	w.sources, err = sourcesFor(ctx, configPath, cfg)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := w.replace(inputs); err != nil {
		return err
	}
	defer func() { _ = w.Close() }()
	orch := codegen.NewOrchestrator(l, cfg, configPath)
	err = orch.ValidateContext(ctx)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	for _, dir := range slices.Sorted(maps.Keys(inputs)) {
		l.Infof("watching %s", dir)
	}
	l.Info("watching for changes... (Ctrl+C to stop)")

	// Only the event loop changes these bindings, and only between runs.
	reload := func(ctx context.Context) error {
		next, candidate, err := w.reload(ctx, l, configPath)
		if err != nil {
			return fmt.Errorf("%s: %w", configPath, err)
		}
		cfg, orch = next, candidate
		return nil
	}
	loadInputs := func() (watchInputs, error) {
		next, err := resolveInputs(configPath, cfg.Schemas)
		if err != nil {
			return w.inputs.withConfig(configPath)
		}
		return next, nil
	}
	w.run(ctx, l, loadInputs, reload, func(ctx context.Context) error {
		results, err := orch.Generate(ctx, codegen.GenerateOpts{})
		if err == nil {
			w.written = writtenSQL(results)
		}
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
			if path := w.sourceEvent(event); path != "" {
				return path, true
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
func (w *registrations) run(ctx context.Context, l logger.Logger, loadInputs func() (watchInputs, error), reload, generate func(context.Context) error) {
	ctx, cancel := context.WithCancel(ctx)
	var timer *time.Timer
	var debounce <-chan time.Time
	var active <-chan struct{}
	var pending, configChange string
	changed := make(map[string]bool)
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

	record := func(name string) {
		if w.inputs.isConfig(name) {
			configChange = name
		} else {
			pending = name
			changed[name] = true
		}
	}
	for ctx.Err() == nil {
		var name string
		var refresh bool
		if (pending != "" || configChange != "") && debounce == nil && active == nil {
			var open bool
			name, open = w.waitingChange()
			if !open {
				return
			}
			// Some replacements are visible only by polling.
			// Check before starting a pending generation even when the
			// debounce timer won the select against the poll ticker.
			if name == "" && configChange == "" && w.poll != nil {
				name = w.inputs.changedPath()
				refresh = name != ""
			}
			if name == "" && configChange == "" {
				name = w.sourceChanges(ctx, record)
			}
			if name == "" {
				if configChange != "" {
					if err := reload(ctx); err != nil {
						// A schema change in the same burst still belongs to the active project.
						l.Infof("reload config error: %s (keeping the previous configuration)", err)
					} else {
						pending = configChange
						changed[configChange] = true
					}
					configChange = ""
					// A newer save may already be waiting after validation.
					continue
				}
				if trigger := w.written.trigger(pending, changed); trigger != "" {
					active = start(trigger)
				}
				clear(changed)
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
				name = w.sourceEvent(event)
				if name == "" {
					continue
				}
			case <-w.pollInputs():
				name = w.inputs.changedPath()
				refresh = name != ""
				if name == "" {
					name = w.sourceChanges(ctx, record)
				}
				if name == "" || configChange != "" && w.inputs.isConfig(name) {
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
		record(name)
		if refresh || w.inputs.replaced(name) {
			next, err := loadInputs()
			if err == nil {
				// Refreshing any link replaces all registrations. Preserve
				// every change from this burst before dropping the old set.
				for parent, dir := range w.inputs {
					for link, target := range dir.links {
						if next[parent] == nil || next[parent].links[link] != target {
							record(link)
						}
					}
				}
				err = w.replace(next)
			}
			if err != nil {
				l.Infof("cannot refresh schema watches: %s", err)
			}
		}
		if timer == nil {
			timer = time.NewTimer(debounceDelay)
		} else {
			timer.Reset(debounceDelay)
		}
		debounce = timer.C
	}
}
