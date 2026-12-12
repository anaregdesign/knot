package core

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type testLocal struct {
	sample  Entry
	applied atomic.Uint32
}

func (r *testLocal) Sample(context.Context, Key) (Entry, error)           { return r.sample, nil }
func (r *testLocal) Reserve(context.Context, Key, uint64) (uint64, error) { return 7, nil }
func (r *testLocal) Apply(_ context.Context, _ Key, entry Entry) (uint64, error) {
	r.applied.Add(1)
	return entry.Tag, nil
}

type testPeer struct {
	sample   Entry
	queryErr error
	applyErr error
}

func (p testPeer) Query(context.Context, Operation, Key) (Entry, error) {
	return p.sample, p.queryErr
}
func (p testPeer) Apply(_ context.Context, _ Operation, _ Key, entry Entry) (uint64, error) {
	return entry.Tag, p.applyErr
}

func coordinator(t *testing.T, local Local, peers ...Peer) *Coordinator {
	t.Helper()
	c, err := NewCoordinator(0, local, append([]Peer{nil}, peers...), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestUnanimousReadAndMixedQuorum(t *testing.T) {
	value := Entry{Tag: 4, Present: true}
	key := Key{Space: "test"}
	dead := testPeer{queryErr: ErrUnavailable, applyErr: ErrUnavailable}
	local := &testLocal{sample: value}
	c := coordinator(t, local, testPeer{sample: value, applyErr: ErrUnavailable}, dead)
	if got, err := c.Read(t.Context(), key); err != nil || !got.Equal(value) || local.applied.Load() != 0 {
		t.Fatalf("unanimous sampled read required apply: %+v, %v", got, err)
	}
	c = coordinator(t, local, testPeer{applyErr: ErrUnavailable}, dead)
	if got, err := c.Read(t.Context(), key); !errors.Is(err, ErrUnavailable) || got.Tag != 0 {
		t.Fatalf("mixed quorum skipped unsuccessful write-back: %+v, %v", got, err)
	}
}

func TestMutationOutcomeFollowsDispatch(t *testing.T) {
	key := Key{Space: "test"}
	dead := testPeer{queryErr: ErrUnavailable, applyErr: ErrUnavailable}
	for _, test := range []struct {
		name    string
		peer    testPeer
		unknown bool
	}{
		{"no query quorum", dead, false},
		{"no durable quorum", testPeer{applyErr: ErrUnavailable}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := coordinator(t, &testLocal{}, test.peer, dead)
			err := c.Mutate(t.Context(), key, nil, true)
			var m *MutationError
			if !errors.As(err, &m) || m.Unknown != test.unknown {
				t.Fatalf("wrong classification for %v", err)
			}
		})
	}
}
