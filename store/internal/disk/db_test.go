package disk

import (
	"bytes"
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anaregdesign/knot/store/internal/core"
)

func database(t *testing.T) (*DB, Options) {
	t.Helper()
	opts := Options{Directory: filepath.Join(t.TempDir(), "data"), Member: 0, Members: 3,
		Configuration: []byte("cluster/peer-map"), Bootstrap: true}
	db, err := Open(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db, opts
}

func TestDurableOrderingAndReopen(t *testing.T) {
	ctx := t.Context()
	db, opts := database(t)
	key := core.Key{Space: "a", Bytes: []byte{0, 'b'}}
	old, err := db.Reserve(ctx, key, 0)
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := db.Reserve(ctx, key, 0)
	if err != nil || deleted <= old {
		t.Fatalf("reservation after %d: %d, %v", old, deleted, err)
	}
	tombstone := core.Entry{Tag: deleted}
	for _, e := range []core.Entry{tombstone, {Tag: old, Present: true, Value: []byte("old")}, tombstone} {
		if floor, err := db.Apply(ctx, key, e); err != nil || floor != deleted {
			t.Fatalf("apply %d: floor %d, err %v", e.Tag, floor, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := Open(ctx, opts); err == nil {
		_ = got.Close()
		t.Fatal("bootstrap allowed an existing directory")
	}
	opts.Bootstrap = false
	wrong := opts
	wrong.Configuration = []byte("other")
	if got, err := Open(ctx, wrong); err == nil {
		_ = got.Close()
		t.Fatal("reopened under a mismatched identity")
	}
	reopened, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if e, err := reopened.Sample(ctx, key); err != nil || !e.Equal(tombstone) {
		t.Fatalf("reopened tombstone: %+v, %v", e, err)
	}
	next, err := reopened.Reserve(ctx, key, 0)
	if err != nil || next <= deleted {
		t.Fatalf("reservation reset after reopen: %d, %v", next, err)
	}
	e := core.Entry{Tag: next, Present: true}
	for _, apply := range []core.Entry{e, tombstone} {
		if _, err = reopened.Apply(ctx, key, apply); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := reopened.Sample(ctx, key); err != nil || !got.Equal(e) {
		t.Fatalf("late Delete or empty value lost: %+v, %v", got, err)
	}
}

func TestBoundsAndConflictingReplay(t *testing.T) {
	ctx := t.Context()
	db, opts := database(t)
	opts.Directory = filepath.Join(t.TempDir(), "missing")
	opts.Bootstrap = false
	if db, err := Open(ctx, opts); err == nil {
		_ = db.Close()
		t.Fatal("created a missing database on ordinary boot")
	}
	key := core.Key{Space: strings.Repeat("a", core.MaxKeyspace), Bytes: make([]byte, core.MaxKey)}
	if _, err := db.Reserve(ctx, key, math.MaxUint64); !errors.Is(err, core.ErrCapacity) {
		t.Fatalf("tag exhaustion returned %v", err)
	}
	tag, err := db.Reserve(ctx, key, 0)
	if err != nil || tag != 4 {
		t.Fatalf("exhaustion changed reservation: %d, %v", tag, err)
	}
	normal := core.Entry{Tag: tag, Present: true, Value: make([]byte, core.MaxValue)}
	if _, err := db.Apply(ctx, key, normal); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Apply(ctx, key, core.Entry{Tag: tag}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("accepted conflicting state: %v", err)
	}
	if _, err := db.Sample(ctx, key); !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("still serving a quarantined database: %v", err)
	}
}

func TestRecordClassesAndKeyspaces(t *testing.T) {
	db, _ := database(t)
	for i, key := range []core.Key{{Space: "a", Bytes: []byte("bc")}, {Space: "ab", Bytes: []byte("c")}} {
		if _, err := db.Apply(t.Context(), key, core.Entry{Tag: uint64(i + 1), Present: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Reserve(t.Context(), key, 0); err != nil {
			t.Fatal(err)
		}
	}

	for i, key := range []core.Key{{Space: "a", Bytes: []byte("bc")}, {Space: "ab", Bytes: []byte("c")}} {
		if entry, err := db.Sample(t.Context(), key); err != nil || entry.Tag != uint64(i+1) {
			t.Fatalf("key alias for %+v: %+v, %v", key, entry, err)
		}
	}
}

func TestCanceledStorageReadDoesNotQuarantine(t *testing.T) {
	db, _ := database(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	key := core.Key{Space: "cancel"}
	// Exercise cancellation after the caller's initial health check.
	db.mu.Lock()
	_, _, err := db.getLocked(ctx, recordKey(entryClass, key))
	db.mu.Unlock()
	if !errors.Is(err, context.Canceled) || errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("wrapped Tarp cancellation was treated as storage failure: %v", err)
	}
	if _, err := db.Sample(t.Context(), key); err != nil {
		t.Fatalf("canceled call poisoned later samples: %v", err)
	}
}

func TestCompleteRecordBudget(t *testing.T) {
	db, _ := database(t)
	key := []byte("raw record budget fixture")
	exact := bytes.Repeat([]byte{0xaa}, maxRecord-engineOverhead-len(key))
	db.mu.Lock()
	err := db.putLocked(key, exact)
	db.mu.Unlock()
	if err != nil {
		t.Fatalf("at complete record budget: %v", err)
	}
	over := make([]byte, len(exact)+1)
	db.mu.Lock()
	err = db.putLocked(key, over)
	db.mu.Unlock()
	if !errors.Is(err, core.ErrCapacity) || errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("adapter did not reject one byte over before Tarp: %v", err)
	}
	got, err := db.raw.GetContext(t.Context(), key)
	if err != nil || !bytes.Equal(got, exact) {
		t.Fatalf("over-limit publication changed the record: bytes=%d, err=%v", len(got), err)
	}
}

func TestMalformedEntryRecords(t *testing.T) {
	entry := core.Entry{Tag: 1, Present: true}
	wrongKind := entryValue(entry)
	wrongKind[8] = 2
	for _, raw := range [][]byte{
		wrongKind[:8], wrongKind, entryValue(core.Entry{}),
		entryValue(core.Entry{Tag: 1, Value: []byte{1}}),
	} {
		if got, err := decodeEntry(raw); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("invalid record %x decoded as %+v, %v", raw, got, err)
		}
	}
	if _, err := decodeEntryKey([]byte{entryClass, 2, 'x'}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("truncated Keyspace framing: %v", err)
	}
}
