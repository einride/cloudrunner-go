package cloudrunner

import (
	"context"
	"sync"
	"testing"
	"time"

	"gotest.tools/v3/assert"
)

func Test_runWithShutdown(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		// signal cancels the context inside fn, as SIGTERM does.
		signal bool
		want   []string
	}{
		{
			name: "fn returns",
			// BUG: want "fn", "shutdown": shutdown waits for the context, which is done only after Run returns.
			want: []string{"fn"},
		},
		{
			name:   "signal before fn returns",
			signal: true,
			// BUG: want "fn", "shutdown": shutdown starts on the signal, while fn still runs.
			want: []string{"shutdown", "fn"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var mu sync.Mutex
			var events []string
			record := func(event string) {
				mu.Lock()
				defer mu.Unlock()
				events = append(events, event)
			}
			shutdownCalled := make(chan struct{})
			fn := func(context.Context) error {
				if tt.signal {
					cancel()
					// Give a concurrent shutdown time to run.
					select {
					case <-shutdownCalled:
					case <-time.After(100 * time.Millisecond):
					}
				}
				record("fn")
				return nil
			}
			shutdown := func(context.Context) error {
				record("shutdown")
				close(shutdownCalled)
				return nil
			}

			err := runWithShutdown(ctx, fn, shutdown)

			assert.NilError(t, err)
			mu.Lock()
			defer mu.Unlock()
			assert.DeepEqual(t, events, tt.want)
		})
	}
}
