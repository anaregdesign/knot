package disk

import (
	"bytes"
	"testing"

	"github.com/anaregdesign/knot/store/internal/core"
)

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
