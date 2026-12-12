package disk

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/anaregdesign/knot/store/internal/core"
)

func TestReservationWindowAmortizesDurableWrites(t *testing.T) {
	db, _ := database(t)
	key := core.Key{Space: "window"}
	puts := 0
	db.observe = func(op string, _ time.Duration) {
		if op == "put" {
			puts++
		}
	}
	var previous uint64
	for range reservationSpan {
		tag, err := db.Reserve(t.Context(), key, previous)
		if err != nil || tag <= previous {
			t.Fatalf("reservation after %d: %d, %v", previous, tag, err)
		}
		previous = tag
	}
	if puts != 1 {
		t.Fatalf("first window required %d durable writes", puts)
	}
	tag, err := db.Reserve(t.Context(), key, previous)
	if err != nil || tag <= previous || puts != 2 {
		t.Fatalf("refill after %d: %d, %d durable writes, %v", previous, tag, puts, err)
	}
	const observed = 1 << 40
	tag, err = db.Reserve(t.Context(), key, observed)
	if err != nil || tag <= observed || puts != 3 {
		t.Fatalf("refill above fresh query: %d, %d durable writes, %v", tag, puts, err)
	}
}

func nextAfterDurableCeiling(t *testing.T, db *DB, key core.Key) uint64 {
	t.Helper()
	raw, err := db.raw.GetContext(t.Context(), recordKey(reservationClass, key))
	if err != nil || len(raw) != 8 {
		t.Fatalf("read persisted ceiling: %x, %v", raw, err)
	}
	_, tag, err := core.NextTag(db.member, db.members, 0, binary.BigEndian.Uint64(raw))
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

func TestReservationWindowEvictionAndReopenSkipUnusedRounds(t *testing.T) {
	db, opts := database(t)
	var first, collision core.Key
	seen := make(map[*reservationWindow]core.Key)
	for i := range reservationSlots + 1 {
		key := core.Key{Space: "eviction", Bytes: []byte{byte(i)}}
		slot := db.reservationSlot(recordKey(reservationClass, key))
		if earlier, ok := seen[slot]; ok {
			first, collision = earlier, key
			break
		}
		seen[slot] = key
	}
	if first.Space == "" {
		t.Fatal("failed to construct two keys mapped to one slot")
	}
	reserve := func(db *DB, key core.Key) uint64 {
		t.Helper()
		tag, err := db.Reserve(t.Context(), key, 0)
		if err != nil {
			t.Fatal(err)
		}
		return tag
	}
	old := reserve(db, first)
	want := nextAfterDurableCeiling(t, db, first)
	if got := reserve(db, collision); got != old {
		t.Fatalf("colliding key inherited another key's allocation: %d, want %d", got, old)
	}
	if got := reserve(db, first); got != want {
		t.Fatalf("evicted key reused its discarded window: %d, want %d", got, want)
	}
	want = nextAfterDurableCeiling(t, db, first)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	opts.Bootstrap = false
	reopened, err := Open(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got := reserve(reopened, first); got != want {
		t.Fatalf("reopened key reused its discarded window: %d, want %d", got, want)
	}
}

func TestReservationWindowDoesNotWrap(t *testing.T) {
	db, _ := database(t)
	key := core.Key{Space: "limit"}
	n, offset := uint64(db.members), uint64(db.member)+1
	last := (math.MaxUint64 - offset) / n
	for round := last - 1; round <= last; round++ {
		tag, err := db.Reserve(t.Context(), key, n*(round-1))
		if err != nil || tag != n*round+offset {
			t.Fatalf("last supported rounds: %d, %v", tag, err)
		}
	}
	if tag, err := db.Reserve(t.Context(), key, 0); tag != 0 || !errors.Is(err, core.ErrCapacity) {
		t.Fatalf("exhausted reservation: %d, %v", tag, err)
	}
}

func TestReservationWindowRequiresMatchingDurableCeiling(t *testing.T) {
	db, _ := database(t)
	key := core.Key{Space: "mismatch"}
	if _, err := db.Reserve(t.Context(), key, 0); err != nil {
		t.Fatal(err)
	}
	// Simulate storage no longer containing the ceiling that covered this cursor.
	if err := db.raw.Put(recordKey(reservationClass, key), binary.BigEndian.AppendUint64(nil, 1)); err != nil {
		t.Fatal(err)
	}
	if tag, err := db.Reserve(t.Context(), key, 0); tag != 0 || !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("mismatched ceiling still served allocation: %d, %v", tag, err)
	}
}
