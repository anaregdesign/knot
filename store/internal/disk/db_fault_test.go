package disk

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/anaregdesign/knot/store/internal/core"
	"github.com/anaregdesign/tarp"
)

var publicationCases = []struct {
	name     string
	outcome  tarp.Outcome
	selected bool
	cause    error
}{
	{"not-applied", tarp.NotApplied, false, syscall.EIO},
	{"uncertain-old", tarp.Unknown, false, syscall.EIO},
	{"uncertain-new", tarp.Unknown, true, syscall.EIO},
	{"committed-error", tarp.Committed, true, tarp.ErrUnhealthy},
}

type putFault struct {
	localEngine
	report   *tarp.OpError
	selected bool
	calls    int
}

func (f *putFault) Put(key, value []byte) error {
	f.calls++
	if f.selected {
		if err := f.localEngine.Put(key, value); err != nil {
			return err
		}
	}
	return f.report
}

func reopenTestDatabase(t *testing.T, db *DB, opts Options) *DB {
	t.Helper()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	opts.Bootstrap = false
	reopened, err := Open(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	return reopened
}

func TestApplyPublicationErrorsNeverAcknowledge(t *testing.T) {
	for _, tt := range publicationCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			db, opts := database(t)
			key, guard := core.Key{Space: "apply-errors"}, core.Key{Space: "confirmed"}
			old, next := core.Entry{Tag: 4, Present: true, Value: []byte{0xff}}, core.Entry{Tag: 7}
			for _, k := range []core.Key{key, guard} {
				if floor, err := db.Apply(ctx, k, old); err != nil || floor != old.Tag {
					t.Fatalf("seed acknowledged value: floor=%d, err=%v", floor, err)
				}
			}
			fault := &putFault{localEngine: db.raw, selected: tt.selected,
				report: &tarp.OpError{Operation: "put", Outcome: tt.outcome, Err: tt.cause}}
			db.raw = fault
			if floor, err := db.Apply(ctx, key, next); floor != 0 ||
				!errors.Is(err, fault.report) || !errors.Is(err, core.ErrUnavailable) {
				t.Fatalf("failed Put supplied a receipt or hid its error: floor=%d, err=%v", floor, err)
			}
			if _, err := db.Sample(ctx, guard); !errors.Is(err, core.ErrUnavailable) {
				t.Fatalf("quarantined handle supplied a sample: %v", err)
			}
			if floor, err := db.Apply(ctx, key, next); floor != 0 || !errors.Is(err, core.ErrUnavailable) || fault.calls != 1 {
				t.Fatalf("apply retried uncertain storage: floor=%d, calls=%d, err=%v", floor, fault.calls, err)
			}

			db = reopenTestDatabase(t, db, opts)
			want := old
			if tt.selected {
				want = next
			}
			if got, err := db.Sample(ctx, key); err != nil || !got.Equal(want) {
				t.Fatalf("recovered entry %+v, %v; want %+v", got, err, want)
			}
			if got, err := db.Sample(ctx, guard); err != nil || !got.Equal(old) {
				t.Fatalf("previous acknowledged entry was lost: %+v, %v", got, err)
			}
			// A later replay may acknowledge only the validated current floor.
			if floor, err := db.Apply(ctx, key, old); err != nil || floor != want.Tag {
				t.Fatalf("replay against recovered state: floor=%d, err=%v", floor, err)
			}
		})
	}
}

func TestFailedReservationRefillCannotIssue(t *testing.T) {
	for _, tt := range publicationCases {
		t.Run(tt.name, func(t *testing.T) {
			db, opts := database(t)
			key := core.Key{Space: "reserve-errors"}
			if _, err := db.Reserve(t.Context(), key, 0); err != nil {
				t.Fatal(err)
			}
			pastOld := nextAfterDurableCeiling(t, db, key)
			fault := &putFault{localEngine: db.raw, selected: tt.selected,
				report: &tarp.OpError{Operation: "put", Outcome: tt.outcome, Err: tt.cause}}
			db.raw = fault
			if tag, err := db.Reserve(t.Context(), key, pastOld); tag != 0 ||
				!errors.Is(err, fault.report) || !errors.Is(err, core.ErrUnavailable) || fault.calls != 1 {
				t.Fatalf("failed refill issued a tag: tag=%d, puts=%d, err=%v", tag, fault.calls, err)
			}
			if tag, err := db.Reserve(t.Context(), key, 0); tag != 0 || !errors.Is(err, core.ErrUnavailable) {
				t.Fatalf("a failed refill left a usable window: tag=%d, err=%v", tag, err)
			}
			db = reopenTestDatabase(t, db, opts)
			want := nextAfterDurableCeiling(t, db, key)
			if tt.selected && want <= pastOld || !tt.selected && want != pastOld {
				t.Fatalf("recovered the wrong ceiling: old next=%d, recovered next=%d", pastOld, want)
			}
			if state, err := db.Sample(t.Context(), key); err != nil || !state.Equal(core.Entry{}) {
				t.Fatalf("reservation error published an entry: %+v, %v", state, err)
			}
			if tag, err := db.Reserve(t.Context(), key, 0); tag != want || err != nil {
				t.Fatalf("reopen reused an untrusted window: tag=%d, want=%d, err=%v", tag, want, err)
			}
		})
	}
}

type unavailableSource struct {
	localEngine
	key []byte
}

func (s unavailableSource) GetContext(ctx context.Context, key []byte) ([]byte, error) {
	if bytes.Equal(s.key, key) {
		return nil, tarp.ErrDataUnavailable
	}
	return s.localEngine.GetContext(ctx, key)
}

func TestUnavailableDataIsNotAbsence(t *testing.T) {
	db, opts := database(t)
	key := core.Key{Space: "unavailable"}
	want := core.Entry{Tag: 4, Present: true}
	if _, err := db.Apply(t.Context(), key, want); err != nil {
		t.Fatal(err)
	}
	db.raw = unavailableSource{localEngine: db.raw, key: recordKey(entryClass, key)}
	if got, err := db.Sample(t.Context(), key); !errors.Is(err, tarp.ErrDataUnavailable) ||
		!errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("unavailable DATA was not a storage error: %+v, %v", got, err)
	}
	if _, err := db.Sample(t.Context(), core.Key{Space: "different"}); !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("quarantined store still returned absence: %v", err)
	}
	if got, err := reopenTestDatabase(t, db, opts).Sample(t.Context(), key); err != nil || !got.Equal(want) {
		t.Fatalf("recognized reopen did not recover the value: %+v, %v", got, err)
	}
}

func TestReopenRequiresAvailableMarkedStore(t *testing.T) {
	_, opts := database(t)
	opts.Bootstrap = false
	if opened, err := Open(t.Context(), opts); !errors.Is(err, tarp.ErrLocked) {
		if opened != nil {
			_ = opened.Close()
		}
		t.Fatalf("live database was not unavailable to a second handle: %v", err)
	}
	opts.Directory = filepath.Join(t.TempDir(), "unmarked")
	raw, err := tarp.OpenContext(t.Context(), opts.Directory, tarp.Options{MaxRecordBytes: maxRecord})
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if opened, err := Open(t.Context(), opts); !errors.Is(err, tarp.ErrNotFound) {
		if opened != nil {
			_ = opened.Close()
		}
		t.Fatalf("initialized Tarp directory without Knot marker was admitted: %v", err)
	}
}
