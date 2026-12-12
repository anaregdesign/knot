package store

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/anaregdesign/knot/store/internal/core"
	"github.com/anaregdesign/knot/store/internal/rpc"
)

type activity struct {
	mu         sync.Mutex
	active     int
	quietSince time.Time
	interrupt  context.CancelFunc
}

func (a *activity) begin() func() {
	a.mu.Lock()
	a.active++
	if a.interrupt != nil {
		a.interrupt()
	}
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		a.active--
		if a.active == 0 {
			a.quietSince = time.Now()
		}
		a.mu.Unlock()
	}
}

func (a *activity) compact(ctx context.Context, idle time.Duration, run func(context.Context)) {
	a.mu.Lock()
	if a.active != 0 || time.Since(a.quietSince) < idle || a.interrupt != nil {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	a.interrupt = cancel
	a.mu.Unlock()
	defer func() {
		cancel()
		a.mu.Lock()
		a.interrupt = nil
		a.mu.Unlock()
	}()
	run(ctx)
}

func (n *node) maintain(ctx context.Context) {
	repair := time.NewTicker(n.config.RepairInterval)
	defer repair.Stop()
	var compact <-chan time.Time
	if n.config.CompactMode != "off" {
		ticker := time.NewTicker(n.config.CompactInterval)
		defer ticker.Stop()
		compact = ticker.C
	}
	var cursor []byte
	for {
		select {
		case <-ctx.Done():
			return
		case <-repair.C:
			cursor = n.repairPage(ctx, cursor)
		case <-compact:
			n.foreground.compact(ctx, n.config.CompactIdle, func(ctx context.Context) {
				_, err := n.tryCompact(ctx, n.config.CompactMode, n.config.CompactReserve)
				if err != nil && (!errors.Is(err, context.Canceled) || errors.Is(err, core.ErrUnavailable)) {
					n.log.Warn("explicit compaction failed", "error", err)
				}
			})
		}
	}
}

func (n *node) tryCompact(ctx context.Context, mode string, reserve uint64) (bool, error) {
	start := time.Now()
	ran, err := n.db.TryCompact(ctx, n.config.DB, mode == "key-order", reserve)
	outcome := "success"
	switch {
	case errors.Is(err, core.ErrUnavailable):
		outcome = "error"
	case errors.Is(err, context.Canceled):
		outcome = "canceled"
	case err != nil:
		outcome = "error"
	case !ran:
		outcome = "deferred"
	}
	n.metrics.Compact(mode, outcome, time.Since(start))
	return ran, err
}

func (n *node) repairPage(ctx context.Context, cursor []byte) []byte {
	rows, next, err := n.db.Page(ctx, cursor, n.config.RepairPage)
	if err != nil {
		if ctx.Err() == nil {
			n.log.Warn("scan repair page failed", "error", err)
		}
		return cursor
	}
	for _, row := range rows {
		id, err := core.NewOperation()
		if err != nil {
			n.log.Error("allocate repair token", "error", err)
			return cursor
		}
		for i, p := range n.peers {
			if ctx.Err() != nil {
				return cursor
			}
			if p == nil {
				continue
			}
			attempt, cancel := context.WithTimeout(ctx, n.config.PhaseTimeout)
			_, err := p.Repair(attempt, id, row.Key, row.Entry)
			cancel()
			if err != nil && !errors.Is(err, rpc.ErrCoolingDown) && ctx.Err() == nil {
				n.log.Warn("repair offer failed", "replica", i, "error", err)
			}
		}
	}
	return next
}
