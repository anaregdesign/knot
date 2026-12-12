package disk

import (
	"bytes"
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/anaregdesign/knot/store/internal/core"
	"github.com/anaregdesign/tarp"
)

func TestRepairPageRevisitsInsertBehindCursor(t *testing.T) {
	db, _ := database(t)
	ctx := t.Context()
	entry := core.Entry{Tag: 4, Present: true, Value: []byte("snapshot")}
	write := func(key []byte, e core.Entry) {
		t.Helper()
		if _, err := db.Apply(ctx, core.Key{Space: "page", Bytes: key}, e); err != nil {
			t.Fatal(err)
		}
	}
	write([]byte("a"), entry)
	write([]byte("a\x00"), entry)
	read := func(after []byte, want string) ([]Record, []byte) {
		t.Helper()
		rows, next, err := db.Page(ctx, after, 1)
		if err != nil || len(rows) != 1 || string(rows[0].Key.Bytes) != want || next == nil {
			t.Fatalf("after %x: page=%+v, next=%x, err=%v; want %q", after, rows, next, err, want)
		}
		return rows, next
	}
	owned, cursor := read(nil, "a")
	write(nil, entry)
	write([]byte("a"), core.Entry{Tag: 7})
	_, cursor = read(cursor, "a\x00")
	rows, next, err := db.Page(ctx, cursor, 1)
	if err != nil || len(rows) != 0 || next != nil || !owned[0].Entry.Equal(entry) {
		t.Fatalf("sweep did not reset or the earlier page changed: rows=%+v, next=%x, err=%v, owned=%+v", rows, next, err, owned)
	}
	read(next, "")
}

type checkpointProbe struct {
	localEngine
	run   func(context.Context, ...tarp.CompactOption) (tarp.CompactResult, error)
	calls int
}

func (p *checkpointProbe) Compact(ctx context.Context, opts ...tarp.CompactOption) (tarp.CompactResult, error) {
	p.calls++
	return p.run(ctx, opts...)
}

func TestCheckpointCancellationConcurrentPublicationAndReopen(t *testing.T) {
	for _, mode := range []string{"ordinary", "key-order"} {
		t.Run(mode, func(t *testing.T) {
			ordered := mode == "key-order"
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			db, opts := database(t)
			keys := []core.Key{{Space: "value"}, {Space: "tombstone"}, {Space: "suffix"}}
			entries := make([]core.Entry, len(keys))
			publish := func(i int, value []byte) {
				t.Helper()
				tag, err := db.Reserve(ctx, keys[i], entries[i].Tag)
				if err != nil {
					t.Fatal(err)
				}
				entries[i] = core.Entry{Tag: tag, Value: value, Present: value != nil}
				if floor, err := db.Apply(ctx, keys[i], entries[i]); err != nil || floor != tag {
					t.Fatalf("publication at tag %d: floor=%d, err=%v", tag, floor, err)
				}
			}
			publish(0, []byte{0xff})
			publish(1, nil)
			publish(2, []byte("before"))
			real := db.raw
			probe := &checkpointProbe{localEngine: real, run: real.Compact}
			db.raw = probe
			if ran, err := db.TryCompact(ctx, opts.Directory, ordered, math.MaxUint64); err != nil || ran || probe.calls != 0 {
				t.Fatalf("low headroom did not defer compaction: ran=%t, calls=%d, err=%v", ran, probe.calls, err)
			}
			if ran, err := db.TryCompact(ctx, filepath.Join(opts.Directory, "missing"), ordered, 0); err == nil || ran || probe.calls != 0 {
				t.Fatalf("failed Statfs invoked the engine: ran=%t, calls=%d, err=%v", ran, probe.calls, err)
			}

			type result struct {
				ran bool
				err error
			}
			startCheckpoint := func(checkpointCtx context.Context) <-chan result {
				done := make(chan result, 1)
				go func() {
					ran, err := db.TryCompact(checkpointCtx, opts.Directory, ordered, 0)
					done <- result{ran, err}
				}()
				return done
			}
			wait := func(started <-chan struct{}) {
				t.Helper()
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal("checkpoint did not reach the engine boundary")
				}
			}
			entered := make(chan struct{})
			probe.run = func(c context.Context, opts ...tarp.CompactOption) (tarp.CompactResult, error) {
				close(entered)
				<-c.Done()
				return real.Compact(c, opts...)
			}
			compacting, interrupt := context.WithCancel(ctx)
			defer interrupt()
			stopped := startCheckpoint(compacting)
			wait(entered)
			interrupt()
			if got := <-stopped; !got.ran || !errors.Is(got.err, context.Canceled) || errors.Is(got.err, core.ErrUnavailable) {
				t.Fatalf("checkpoint cancellation outcome: %+v", got)
			}

			entered, resumed := make(chan struct{}), make(chan struct{})
			probe.run = func(c context.Context, opts ...tarp.CompactOption) (tarp.CompactResult, error) {
				close(entered)
				select {
				case <-resumed:
					return real.Compact(c, opts...)
				case <-c.Done():
					return tarp.CompactResult{}, c.Err()
				}
			}
			pending := startCheckpoint(ctx)
			wait(entered)
			publish(2, []byte("published during the adapter call"))
			ceilings := make([]uint64, len(keys))
			for i, k := range keys {
				ceilings[i] = nextAfterDurableCeiling(t, db, k)
			}
			close(resumed)
			if got := <-pending; !got.ran || got.err != nil {
				t.Fatalf("real checkpoint failed: %+v", got)
			}
			probe.run = func(context.Context, ...tarp.CompactOption) (tarp.CompactResult, error) {
				return tarp.CompactResult{}, &tarp.OpError{Operation: "compact", Outcome: tarp.Unknown, Err: tarp.ErrCommitUncertain}
			}
			if ran, err := db.TryCompact(ctx, opts.Directory, ordered, 0); !ran ||
				!errors.Is(err, tarp.ErrCommitUncertain) || !errors.Is(err, core.ErrUnavailable) {
				t.Fatalf("uncertain checkpoint did not quarantine: ran=%t, err=%v", ran, err)
			}
			if _, err := db.Sample(ctx, keys[0]); !errors.Is(err, core.ErrUnavailable) {
				t.Fatalf("quarantined handle supplied a sample: %v", err)
			}
			reopened := reopenTestDatabase(t, db, opts)
			for i, k := range keys {
				if got, err := reopened.Sample(ctx, k); err != nil || !got.Equal(entries[i]) {
					t.Fatalf("recognized reopen after %s: %q = %+v, %v; want %+v", mode, k.Space, got, err, entries[i])
				}
				if got := nextAfterDurableCeiling(t, reopened, k); got != ceilings[i] {
					t.Fatalf("%s changed the durable ceiling for %q: next=%d, want %d", mode, k.Space, got, ceilings[i])
				}
			}
		})
	}
}
func TestRepairPagesAndCompaction(t *testing.T) {
	db, opts := database(t)
	ctx := t.Context()
	keys := []core.Key{{Space: "s"}, {Space: "s", Bytes: []byte{0}}, {Space: "s", Bytes: []byte{0, 0}}}
	for i, key := range keys {
		tag, err := db.Reserve(ctx, key, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Apply(ctx, key, core.Entry{Tag: tag, Present: i != 1}); err != nil {
			t.Fatal(err)
		}
	}
	wantReservation := nextAfterDurableCeiling(t, db, keys[1])
	for _, ordered := range []bool{false, true} {
		if ran, err := db.TryCompact(ctx, opts.Directory, ordered, 0); err != nil || !ran {
			t.Fatalf("compact ordered=%v: ran=%v, err=%v", ordered, ran, err)
		}
		var cursor []byte
		for i, key := range keys {
			page, next, err := db.Page(ctx, cursor, 1)
			if err != nil || len(page) != 1 || next == nil || !bytes.Equal(page[0].Key.Bytes, key.Bytes) ||
				page[0].Entry.Tag != 4 || page[0].Entry.Present != (i != 1) {
				t.Fatalf("page %d: %#v, next=%x, err=%v", i, page, next, err)
			}
			cursor = next
		}
		if rows, next, err := db.Page(ctx, cursor, 1); err != nil || len(rows) != 0 || next != nil {
			t.Fatalf("scan did not wrap: %#v, %x, %v", rows, next, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	opts.Bootstrap = false
	db, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if e, err := db.Sample(ctx, keys[1]); err != nil || e.Tag != 4 || e.Present {
		t.Fatalf("compaction lost the tombstone after reopen: %+v, %v", e, err)
	}
	if next, err := db.Reserve(ctx, keys[1], 0); err != nil || next != wantReservation {
		t.Fatalf("compaction lost writer ceiling: %d, want %d, err %v", next, wantReservation, err)
	}
}
