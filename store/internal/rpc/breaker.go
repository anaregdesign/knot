package rpc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/anaregdesign/knot/store/internal/core"
)

var ErrCoolingDown = fmt.Errorf("%w: peer is cooling down", core.ErrUnavailable)

type breaker struct {
	mu       sync.Mutex
	cooldown time.Duration
	retryAt  time.Time
	probing  bool
}

func (b *breaker) start(now time.Time) (probe, accepted bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.retryAt.IsZero() {
		return false, true
	}
	if now.Before(b.retryAt) || b.probing {
		return false, false
	}
	b.probing = true
	return true, true
}

func (b *breaker) finish(probe bool, now time.Time, err error, canceled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if probe {
		b.probing = false
	} else if !b.retryAt.IsZero() {
		return
	}
	if canceled {
		return
	}
	if err != nil {
		b.retryAt = now.Add(b.cooldown)
	} else {
		b.retryAt = time.Time{}
	}
}

func call[T any](ctx context.Context, b *breaker, rpc func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	probe, ok := b.start(time.Now())
	if !ok {
		return zero, ErrCoolingDown
	}
	reply, err := rpc()
	b.finish(probe, time.Now(), err, err != nil && errors.Is(ctx.Err(), context.Canceled))
	return reply, err
}
