package rpc

import (
	"errors"
	"testing"

	peerv1 "github.com/anaregdesign/knot/pb/knot/peer/v1"
	knotv1 "github.com/anaregdesign/knot/pb/knot/v1"
	"github.com/anaregdesign/knot/store/internal/core"
)

func TestPeerEntryAdmission(t *testing.T) {
	for _, invalid := range []*peerv1.Entry{
		nil, {Tag: 1}, {Tag: 1, State: &peerv1.Entry_Tombstone{}}, {State: &peerv1.Entry_Value{}},
	} {
		if _, err := decodeEntry(invalid, true); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("accepted malformed sampled entry %v: %v", invalid, err)
		}
	}
	initial := &peerv1.Entry{State: &peerv1.Entry_Tombstone{Tombstone: &knotv1.Absent{}}}
	if e, err := decodeEntry(initial, true); err != nil || e.Present || e.Tag != 0 {
		t.Fatalf("valid initial absence: %+v, %v", e, err)
	}
	if _, err := decodeEntry(initial, false); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("admitted initial absence as a proposed entry: %v", err)
	}
	if _, err := decodeEntry(&peerv1.Entry{Tag: 1,
		State: &peerv1.Entry_Value{Value: make([]byte, core.MaxValue+1)}}, false); !errors.Is(err, core.ErrCapacity) {
		t.Fatalf("admitted over-limit peer value: %v", err)
	}
}
