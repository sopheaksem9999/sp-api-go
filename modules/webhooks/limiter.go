package webhooks

import (
	"context"
	"time"

	"go.laravel.com/cache"
)

// Limiter spaces out the deliveries one tenant dispatches, so a tenant that
// writes thousands of rows cannot fill the queue ahead of everyone else. Each
// tenant owns a "next free slot" timestamp in the cache; a delivery takes the
// slot and pushes it forward by 1/rate seconds, and its delay is the wait for
// that slot. A tenant under its rate is never delayed, and one tenant's backlog
// never delays another's. The slot is claimed with a compare-and-swap, so
// concurrent writers (and several app servers on a shared cache) each get a
// distinct slot.
//
// Spacing at dispatch, rather than releasing a running job, matters: a release
// counts as an attempt, so a busy tenant would burn its tries on waiting.
type Limiter struct {
	step time.Duration
}

// NewLimiter returns a limiter that lets one tenant dispatch perSecond
// deliveries per second before the rest are spaced out.
func NewLimiter(perSecond int) *Limiter {
	if perSecond < 1 {
		perSecond = 1
	}
	return &Limiter{step: time.Second / time.Duration(perSecond)}
}

const slotTTL = 10 * time.Minute

// Delay claims the tenant's next slot and returns how long to wait for it.
func (l *Limiter) Delay(ctx context.Context, tenant string) time.Duration {
	key := "sp-api:webhooks:slot:" + tenant
	for range 16 {
		now := time.Now().UnixMilli()
		next, found, err := cache.Get[int64](ctx, key)
		if err != nil {
			return 0 // the cache is down: send now rather than lose the webhook
		}
		slot := now
		if found && next > now {
			slot = next
		}
		claim := slot + l.step.Milliseconds()
		var won bool
		if found {
			won, err = cache.CompareAndSwap(ctx, key, next, claim, slotTTL)
		} else {
			won, err = cache.Add(ctx, key, claim, slotTTL)
		}
		if err != nil {
			return 0
		}
		if won {
			return time.Duration(slot-now) * time.Millisecond
		}
	}
	return 0
}
