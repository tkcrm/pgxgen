package watcher

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/require"
)

// Drive the real event loop under a virtual clock. Use only migration
// directory events, so no filesystem operations are needed in the bubble.
func testWorker(t *testing.T, generate func(context.Context) error) (chan fsnotify.Event, context.CancelFunc, <-chan struct{}, *watchLog) {
	t.Helper()
	events := make(chan fsnotify.Event, 10)
	w := registrations{
		Watcher: &fsnotify.Watcher{Events: events},
		inputs:  watchInputs{".": {migrations: true}},
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	log := &watchLog{events: make(chan string, 50)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx, log, nil, nil, generate)
	}()
	return events, cancel, done, log
}

func TestWorkerCoalescesChanges(t *testing.T) {
	for _, timing := range []string{"during debounce", "after debounce"} {
		t.Run(timing, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := make(chan struct{}, 10)
				release := make(chan struct{})
				events, cancel, done, log := testWorker(t, func(ctx context.Context) error {
					calls <- struct{}{}
					select {
					case <-release:
					case <-ctx.Done():
						return ctx.Err()
					}
					return nil
				})
				defer cancel()
				change := func(name string) {
					events <- fsnotify.Event{Name: name, Op: fsnotify.Write}
					synctest.Wait()
				}
				change("first.sql")
				time.Sleep(debounceDelay)
				synctest.Wait()
				require.Len(t, calls, 1)
				change("second.sql")
				time.Sleep(2 * debounceDelay)
				change("third.sql")
				time.Sleep(debounceDelay / 2)
				change("last.sql")
				if timing == "after debounce" {
					time.Sleep(2 * debounceDelay)
				}
				synctest.Wait()
				require.Len(t, calls, 1, "generation overlapped")
				close(release)
				synctest.Wait()
				if timing == "during debounce" {
					time.Sleep(debounceDelay - 1)
					require.Len(t, calls, 1, "started before the final quiet period")
				}
				time.Sleep(2 * debounceDelay)
				synctest.Wait()
				require.Len(t, calls, 2)
				log.wait(t, "change detected: last.sql")
				cancel()
				<-done
			})
		})
	}
}

func TestWorkerStopsAndWaits(t *testing.T) {
	for _, state := range []string{"idle", "debouncing", "running", "events closed"} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := make(chan struct{}, 10)
				canceled := make(chan struct{}, 1)
				cleanup := make(chan struct{})
				events, cancel, done, _ := testWorker(t, func(ctx context.Context) error {
					calls <- struct{}{}
					<-ctx.Done()
					canceled <- struct{}{}
					<-cleanup
					return ctx.Err()
				})
				defer cancel()
				if state != "idle" {
					events <- fsnotify.Event{Name: "first.sql", Op: fsnotify.Write}
					synctest.Wait()
				}
				running := state == "running" || state == "events closed"
				if running {
					time.Sleep(2 * debounceDelay)
					synctest.Wait()
					require.Len(t, calls, 1)
					events <- fsnotify.Event{Name: "pending.sql", Op: fsnotify.Create}
					time.Sleep(2 * debounceDelay)
					synctest.Wait()
				}
				if state == "events closed" {
					close(events)
				} else {
					cancel()
				}
				synctest.Wait()
				if running {
					require.Len(t, canceled, 1)
					select {
					case <-done:
						t.Fatal("watch returned before generation finished cleanup")
					default:
					}
				}
				close(cleanup)
				time.Sleep(2 * debounceDelay)
				synctest.Wait()
				select {
				case <-done:
				default:
					t.Fatal("watch did not return")
				}
				if running {
					require.Len(t, calls, 1)
				} else {
					require.Empty(t, calls)
				}
			})
		})
	}
}

func TestWorkerRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var count int
		events, cancel, done, log := testWorker(t, func(context.Context) error {
			count++
			if count == 1 {
				return errors.New("invalid migration")
			}
			return nil
		})
		defer cancel()
		events <- fsnotify.Event{Name: "first.sql", Op: fsnotify.Write}
		log.wait(t, "generate error: invalid migration")
		events <- fsnotify.Event{Name: "fixed.sql", Op: fsnotify.Write}
		log.wait(t, "regeneration complete")
		cancel()
		<-done
		require.Equal(t, 2, count)
	})
}

// Pause only the event loop's diagnostic. The running generation can still
// finish and close its completion channel before the loop returns to select.
type pausedWatchLog struct {
	*watchLog
	resume chan struct{}
}

func (l pausedWatchLog) Infof(format string, args ...any) {
	if strings.HasPrefix(format, "watcher error:") {
		<-l.resume
		return
	}
	l.watchLog.Infof(format, args...)
}

func TestWorkerChangeWaitingAtCompletion(t *testing.T) {
	// Both cases of the event loop's select are ready. Exercise both orders.
	for range 25 {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			events := make(chan fsnotify.Event)
			errs := make(chan error)
			w := registrations{
				Watcher: &fsnotify.Watcher{Events: events, Errors: errs},
				inputs:  watchInputs{".": {migrations: true}},
			}
			log := pausedWatchLog{&watchLog{events: make(chan string, 10)}, make(chan struct{})}
			release := make(chan struct{})
			calls := make(chan struct{}, 3)
			go w.run(ctx, log, nil, nil, func(ctx context.Context) error {
				calls <- struct{}{}
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			events <- fsnotify.Event{Name: "first.sql", Op: fsnotify.Write}
			time.Sleep(2 * debounceDelay)
			events <- fsnotify.Event{Name: "second.sql", Op: fsnotify.Write}
			time.Sleep(2 * debounceDelay)
			synctest.Wait()
			errs <- errors.New("pause the event loop")
			go func() { events <- fsnotify.Event{Name: "latest.sql", Op: fsnotify.Write} }()
			synctest.Wait()
			close(release)
			synctest.Wait()
			close(log.resume)
			synctest.Wait()
			time.Sleep(2 * debounceDelay)
			synctest.Wait()
			require.Len(t, calls, 2)
			log.wait(t, "change detected: latest.sql")
		})
	}
}

func TestWaitingChangeBoundsIgnoredEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := make(chan fsnotify.Event, 2)
		w := registrations{
			Watcher: &fsnotify.Watcher{Events: events},
			inputs:  watchInputs{".": {migrations: true}},
		}
		noise := fsnotify.Event{Name: "generated.go", Op: fsnotify.Write}
		events <- noise
		events <- noise
		go func() { events <- fsnotify.Event{Name: "latest.sql", Op: fsnotify.Write} }()
		synctest.Wait()
		name, open := w.waitingChange()
		require.True(t, open)
		require.Equal(t, "latest.sql", name)

		// Keep the queue full as it is consumed. A bounded scan must
		// still yield to generation, leaving the newer noise for later.
		events <- noise
		events <- noise
		for range 2 {
			go func() { events <- noise }()
		}
		synctest.Wait()
		name, open = w.waitingChange()
		require.True(t, open)
		require.Empty(t, name)
		require.NotEmpty(t, events)
		synctest.Wait()
		close(events)
		_, open = w.waitingChange()
		require.False(t, open)
	})
}

func TestWorkerReloadDuringGeneration(t *testing.T) {
	for _, valid := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			events := make(chan fsnotify.Event, 8)
			w := registrations{
				Watcher: &fsnotify.Watcher{Events: events},
				inputs:  watchInputs{".": {migrations: true, files: map[string]inputKind{"other.yaml": configFile}}},
			}
			release := make(chan struct{})
			log := &watchLog{events: make(chan string, 20)}
			var generations []string
			version := "active"
			var reloads int
			reload := func(context.Context) error {
				reloads++
				if !valid {
					return errors.New("invalid YAML")
				}
				version = "next"
				return nil
			}
			go w.run(ctx, log, nil, reload, func(ctx context.Context) error {
				generations = append(generations, version)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			events <- fsnotify.Event{Name: "first.sql", Op: fsnotify.Write}
			time.Sleep(2 * debounceDelay)
			events <- fsnotify.Event{Name: "other.yaml", Op: fsnotify.Remove}
			events <- fsnotify.Event{Name: "other.yaml", Op: fsnotify.Create}
			events <- fsnotify.Event{Name: "next.sql", Op: fsnotify.Write}
			time.Sleep(2 * debounceDelay)
			synctest.Wait()
			require.Zero(t, reloads)
			require.Equal(t, []string{"active"}, generations)
			close(release)
			synctest.Wait()
			time.Sleep(2 * debounceDelay)
			synctest.Wait()
			require.Equal(t, 1, reloads)
			if valid {
				require.Equal(t, []string{"active", "next"}, generations)
			} else {
				require.Equal(t, []string{"active", "active"}, generations)
				log.wait(t, "reload config error: invalid YAML")
			}
		})
	}
}
