package disk

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/maphash"
	"math"

	"github.com/anaregdesign/knot/store/internal/core"
)

const (
	reservationSpan  = 32
	reservationSlots = 64
)

type reservationWindow struct {
	key        []byte
	lastIssued uint64
	ceiling    uint64
}

func (d *DB) reservationSlot(key []byte) *reservationWindow {
	return &d.reservations[maphash.Bytes(d.reservationSeed, key)%reservationSlots]
}

func (d *DB) reservationCeilingLocked(ctx context.Context, key []byte) (uint64, error) {
	raw, found, err := d.getLocked(ctx, key)
	if err != nil || !found {
		return 0, err
	}
	if len(raw) != 8 {
		return 0, d.quarantineLocked(errors.New("malformed writer reservation"))
	}
	return binary.BigEndian.Uint64(raw), nil
}

func (d *DB) Reserve(ctx context.Context, key core.Key, observed uint64) (uint64, error) {
	if err := key.Validate(); err != nil {
		return 0, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.healthLocked(ctx); err != nil {
		return 0, err
	}
	rawKey := recordKey(reservationClass, key)
	ceiling, err := d.reservationCeilingLocked(ctx, rawKey)
	if err != nil {
		return 0, err
	}
	slot := d.reservationSlot(rawKey)
	floor := ceiling
	if bytes.Equal(slot.key, rawKey) {
		if slot.ceiling != ceiling {
			return 0, d.quarantineLocked(errors.New("durable writer reservation does not match its window"))
		}
		floor = slot.lastIssued
	}
	round, tag, err := core.NextTag(d.member, d.members, observed, floor)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if round > ceiling {
		room := (math.MaxUint64 - tag) / uint64(d.members)
		ceiling = round + min(reservationSpan-1, room)
		if err := d.putLocked(rawKey, binary.BigEndian.AppendUint64(nil, ceiling)); err != nil {
			return 0, err
		}
	}
	*slot = reservationWindow{key: rawKey, lastIssued: round, ceiling: ceiling}
	return tag, nil
}
