package disk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"syscall"
	"time"

	"github.com/anaregdesign/knot/store/internal/core"
	"github.com/anaregdesign/tarp"
)

type Record struct {
	Key   core.Key
	Entry core.Entry
}

func (d *DB) health(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.healthLocked(ctx)
}

func (d *DB) quarantine(err error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.quarantineLocked(err)
}

func (d *DB) Page(ctx context.Context, after []byte, limit int) ([]Record, []byte, error) {
	if limit < 1 || limit > 64 {
		return nil, nil, fmt.Errorf("%w: repair page size", core.ErrInvalid)
	}
	if err := d.health(ctx); err != nil {
		return nil, nil, err
	}
	lower := []byte{entryClass}
	if len(after) != 0 {
		lower = append(bytes.Clone(after), 0)
	}
	page := make([]Record, 0, limit)
	var next []byte
	start := time.Now()
	defer d.record("scan", start)
	for row, err := range d.raw.ScanRange(ctx, lower, []byte{reservationClass}) {
		if err != nil {
			if canceledRead(err) {
				return nil, nil, err
			}
			return nil, nil, d.quarantine(err)
		}
		key, err := decodeEntryKey(row.Key)
		if err != nil {
			return nil, nil, d.quarantine(err)
		}
		entry, err := decodeEntry(row.Value)
		if err != nil {
			return nil, nil, d.quarantine(err)
		}
		page = append(page, Record{key, entry})
		if len(page) == limit {
			next = bytes.Clone(row.Key)
			break
		}
	}
	if err := d.health(ctx); err != nil {
		return nil, nil, err
	}
	return page, next, nil
}

func hasHeadroom(free, reserve, live uint64) bool {
	return free >= reserve && live <= (free-reserve)/2
}

func (d *DB) CacheCounts() (hits, misses uint64) {
	cache := d.raw.Stats().ValueCache
	return cache.Hits, cache.Misses
}

func (d *DB) AutoReclaimedBytes() uint64 { return d.raw.AutoCompactionStatus().UnlinkedBytes }

func (d *DB) TryCompact(ctx context.Context, dir string, keyOrder bool, reserve uint64) (bool, error) {
	if err := d.health(ctx); err != nil {
		return false, err
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return false, fmt.Errorf("stat database space: %w", err)
	}
	hi, free := bits.Mul64(uint64(stat.Bavail), uint64(stat.Bsize))
	if hi != 0 {
		free = math.MaxUint64
	}
	if !hasHeadroom(free, reserve, d.raw.Stats().LiveRecordBytes) {
		return false, nil
	}
	var opts []tarp.CompactOption
	if keyOrder {
		opts = append(opts, tarp.WithKeyOrder())
	}
	_, err := d.raw.Compact(ctx, opts...)
	if errors.Is(err, tarp.ErrCommitUncertain) || errors.Is(err, tarp.ErrUnhealthy) ||
		errors.Is(err, tarp.ErrDataUnavailable) || errors.Is(err, tarp.ErrCorrupt) {
		err = d.quarantine(err)
	}
	return true, err
}
