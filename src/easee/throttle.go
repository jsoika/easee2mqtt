package easee

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

// budget guards one rate limit. The bridge keeps two of them: the general API
// budget and the far stricter one of the site endpoints (see bridge.RateWindow
// for the values and where they come from).
type budget struct {
	name   string
	mu     sync.Mutex
	window *bridge.RateWindow
}

func newBudget(name string, limit int, window time.Duration) (*budget, error) {
	rateWindow, err := bridge.NewRateWindow(limit, window)
	if err != nil {
		return nil, fmt.Errorf("%s budget: %w", name, err)
	}
	return &budget{name: name, window: rateWindow}, nil
}

// wait blocks until the budget allows one more request, or the context ends.
//
// Waiting rather than failing is deliberate: a rejected state read means the
// bridge publishes nothing, while a delayed one is merely late. The wait is
// bounded by the window, so it cannot block indefinitely.
func (b *budget) wait(ctx context.Context) error {
	for {
		b.mu.Lock()
		delay, ok := b.window.Reserve(time.Now())
		b.mu.Unlock()
		if ok {
			return nil
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%s rate limit: waited for %s: %w", b.name, delay, ctx.Err())
		case <-timer.C:
		}
	}
}

// penalize holds every further request back for the duration the server asked
// for in the retry-after header of a 429. Blind retries only extend the lockout
// (nordicopen/pyeasee: TooManyRequestsException).
func (b *budget) penalize(retryAfter time.Duration) {
	if retryAfter <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.window.Block(time.Now().Add(retryAfter))
}
