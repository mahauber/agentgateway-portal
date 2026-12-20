package budgets

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const loadTimeout = 10 * time.Second

type cached[T any] struct {
	mu    sync.Mutex
	val   T
	at    time.Time
	ok    bool
	group singleflight.Group
}

func (c *cached[T]) get(ctx context.Context, now func() time.Time, ttl time.Duration, load func(context.Context) (T, error)) (T, error) {
	var zero T

	c.mu.Lock()
	if c.ok && now().Sub(c.at) < ttl {
		v := c.val
		c.mu.Unlock()

		return v, nil
	}
	c.mu.Unlock()

	ch := c.group.DoChan("", func() (any, error) {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
		defer cancel()

		v, err := load(lctx)
		if err != nil {
			return nil, err
		}

		c.mu.Lock()
		c.val, c.at, c.ok = v, now(), true
		c.mu.Unlock()

		return v, nil
	})

	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case r := <-ch:
		if r.Err != nil {
			return zero, r.Err
		}

		v, ok := r.Val.(T)
		if !ok {
			return zero, errors.New("budgets: cached value of another type")
		}

		return v, nil
	}
}
