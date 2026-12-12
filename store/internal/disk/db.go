package disk

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/anaregdesign/knot/store/internal/core"
	"github.com/anaregdesign/tarp"
)

type Options struct {
	Directory     string
	Configuration []byte
	Member        uint32
	Members       int
	Bootstrap     bool
	Observe       func(string, time.Duration)
}

type DB struct {
	raw     *tarp.DB
	member  uint32
	members int
	mu      sync.Mutex
	broken  error
	observe func(string, time.Duration)
}

func Open(ctx context.Context, o Options) (*DB, error) {
	if o.Directory == "" || o.Members < 1 || o.Members > core.MaxMembers ||
		o.Member >= uint32(o.Members) || len(o.Configuration) == 0 || len(o.Configuration) > 64<<10 {
		return nil, fmt.Errorf("%w: invalid database options", core.ErrInvalid)
	}
	markerKey := []byte{0}
	marker := append([]byte{1, byte(o.Members), byte(o.Member)}, o.Configuration...)
	tarpOptions := tarp.Options{MaxRecordBytes: maxRecord, OpenValidation: tarp.Full}
	var raw *tarp.DB
	var err error
	if o.Bootstrap {
		if err = os.Mkdir(o.Directory, 0o700); err != nil {
			return nil, fmt.Errorf("bootstrap requires a new database directory: %w", err)
		}
		if err = syncDirectory(filepath.Dir(filepath.Clean(o.Directory))); err != nil {
			return nil, fmt.Errorf("publish database directory: %w", err)
		}
		raw, err = tarp.OpenContext(ctx, o.Directory, tarpOptions)
	} else {
		raw, err = tarp.OpenExisting(ctx, o.Directory, tarpOptions)
	}
	if err != nil {
		return nil, fmt.Errorf("open Tarp: %w", err)
	}
	if o.Bootstrap {
		err = raw.Put(markerKey, marker)
	} else {
		var actual []byte
		actual, err = raw.GetContext(ctx, markerKey)
		if err == nil && !bytes.Equal(actual, marker) {
			err = errors.New("database identity or format does not match the fixed configuration")
		}
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("verify durable startup marker: %w", err), raw.Close())
	}
	return &DB{raw: raw, member: o.Member, members: o.Members, observe: o.Observe}, nil
}

func (d *DB) Close() error { return d.raw.Close() }

func syncDirectory(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func (d *DB) record(operation string, start time.Time) {
	if d.observe != nil {
		d.observe(operation, time.Since(start))
	}
}

func (d *DB) healthLocked(ctx context.Context) error {
	if d.broken != nil {
		return d.broken
	}
	return ctx.Err()
}

func (d *DB) quarantineLocked(err error) error {
	if d.broken == nil {
		d.broken = fmt.Errorf("%w: local database quarantined: %w", core.ErrUnavailable, err)
	}
	return d.broken
}

func (d *DB) getLocked(ctx context.Context, key []byte) (value []byte, found bool, err error) {
	start := time.Now()
	data, err := d.raw.GetContext(ctx, key)
	d.record("get", start)
	switch {
	case err == nil:
		return data, true, nil
	case errors.Is(err, tarp.ErrNotFound):
		return nil, false, nil
	case canceledRead(err):
		return nil, false, err
	default:
		return nil, false, d.quarantineLocked(err)
	}
}

func canceledRead(err error) bool {
	var op *tarp.OpError
	if errors.As(err, &op) {
		return op.Outcome == tarp.NotApplied && (op.Err == context.Canceled || op.Err == context.DeadlineExceeded)
	}
	return err == context.Canceled || err == context.DeadlineExceeded
}

func (d *DB) putLocked(key, value []byte) error {
	if engineOverhead+len(key)+len(value) > maxRecord {
		return fmt.Errorf("%w: complete storage record", core.ErrCapacity)
	}
	start := time.Now()
	err := d.raw.Put(key, value)
	d.record("put", start)
	if err != nil {
		return d.quarantineLocked(err)
	}
	return nil
}

func (d *DB) sampleLocked(ctx context.Context, key []byte) (core.Entry, error) {
	raw, found, err := d.getLocked(ctx, key)
	if err != nil || !found {
		return core.Entry{}, err
	}
	entry, err := decodeEntry(raw)
	if err != nil {
		return core.Entry{}, d.quarantineLocked(err)
	}
	return entry, nil
}

func (d *DB) Sample(ctx context.Context, key core.Key) (core.Entry, error) {
	if err := key.Validate(); err != nil {
		return core.Entry{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.healthLocked(ctx); err != nil {
		return core.Entry{}, err
	}
	return d.sampleLocked(ctx, recordKey(entryClass, key))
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
	raw, found, err := d.getLocked(ctx, rawKey)
	if err != nil {
		return 0, err
	}
	var reserved uint64
	if found {
		if len(raw) != 8 {
			return 0, d.quarantineLocked(errors.New("malformed writer reservation"))
		}
		reserved = binary.BigEndian.Uint64(raw)
	}
	round, tag, err := core.NextTag(d.member, d.members, observed, reserved)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := d.putLocked(rawKey, binary.BigEndian.AppendUint64(nil, round)); err != nil {
		return 0, err
	}
	return tag, nil
}

func (d *DB) Apply(ctx context.Context, key core.Key, entry core.Entry) (uint64, error) {
	if err := key.Validate(); err != nil {
		return 0, err
	}
	if err := entry.Validate(false); err != nil {
		return 0, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.healthLocked(ctx); err != nil {
		return 0, err
	}
	rawKey := recordKey(entryClass, key)
	old, err := d.sampleLocked(ctx, rawKey)
	if err != nil {
		return 0, err
	}
	if entry.Tag == old.Tag && !entry.Equal(old) {
		return 0, d.quarantineLocked(core.ErrConflict)
	}
	if entry.Tag <= old.Tag {
		return old.Tag, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := d.putLocked(rawKey, entryValue(entry)); err != nil {
		return 0, err
	}
	return entry.Tag, nil
}
