package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anaregdesign/knot/sdk"
)

type registerValue struct {
	bytes   string
	present bool
}

type historyOperation struct {
	start, end uint64 // Zero end means an unknown, pending mutation.
	read       bool
	value      registerValue
}

func recordMutation(t *testing.T, history []historyOperation, op historyOperation, err error) []historyOperation {
	t.Helper()
	if err != nil {
		var failure *sdk.MutationError
		if !errors.As(err, &failure) {
			t.Fatalf("mutation did not have a classified outcome: %v", err)
		}
		if !failure.Unknown {
			return history
		}
		op.end = 0
	}
	return append(history, op)
}

func hasLegalOrder(history []historyOperation) bool {
	if len(history) > 20 {
		return false
	}
	before := make([]uint32, len(history))
	var required uint32
	for i, op := range history {
		for j, prior := range history {
			if prior.end != 0 && prior.end < op.start {
				before[i] |= 1 << j
			}
		}
		if op.end != 0 {
			required |= 1 << i
		}
	}
	type position struct {
		used    uint32
		current registerValue
	}
	failed := make(map[position]bool)
	var search func(position) bool
	search = func(at position) bool {
		if at.used&required == required {
			return true
		}
		if failed[at] {
			return false
		}
		for i, op := range history {
			bit := uint32(1) << i
			if at.used&bit != 0 || before[i]&at.used != before[i] || op.read && op.value != at.current {
				continue
			}
			next := position{at.used | bit, at.current}
			if !op.read {
				next.current = op.value
			}
			if search(next) {
				return true
			}
		}
		failed[at] = true
		return false
	}
	return search(position{})
}

func TestHistoryCheckerDistinguishesStaleAndPendingWrites(t *testing.T) {
	v := registerValue{"v", true}
	pending := []historyOperation{{start: 1, value: v}, {start: 2, end: 3, read: true, value: v}}
	if !hasLegalOrder(pending) {
		t.Fatal("history excluded a pending mutation observed by a completed read")
	}
	stale := []historyOperation{{start: 1, end: 2, value: v}, {start: 3, end: 4, read: true}}
	if hasLegalOrder(stale) {
		t.Fatal("history reordered a stale read ahead of an earlier completed write")
	}
}

func TestConcurrentThreeStoreHistoryWithReplay(t *testing.T) {
	s := startTestStores(t)
	s.faults.duplicate.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	type observation struct {
		space int
		op    historyOperation
		err   error
	}
	var clock atomic.Uint64
	key := []byte{1, 2, 0}
	spaces := [...]string{"history-a", "history-b"}
	var history [len(spaces)][]historyOperation
	for i, space := range spaces {
		op := historyOperation{start: clock.Add(1), value: registerValue{space, true}}
		err := s.clients[i].Put(ctx, space, key, []byte(op.value.bytes))
		op.end = clock.Add(1)
		if err != nil {
			t.Fatal(err)
		}
		history[i] = append(history[i], op)
	}
	for i, space := range spaces {
		op := historyOperation{start: clock.Add(1), read: true}
		value, present, err := s.clients[2].Read(ctx, space, key)
		if err != nil || !present || string(value) != space {
			t.Fatalf("same key bytes crossed Keyspaces: %q, present=%t, err=%v", value, present, err)
		}
		op.end, op.value = clock.Add(1), registerValue{string(value), present}
		history[i] = append(history[i], op)
	}
	for wave := range 4 {
		dispatch := make(chan struct{})
		done := make(chan observation, 3*len(spaces))
		var invoked sync.WaitGroup
		invoked.Add(cap(done))
		for j, space := range spaces {
			for i := range 3 {
				go func() {
					op := historyOperation{start: clock.Add(1)}
					invoked.Done()
					<-dispatch
					var err error
					switch (i + wave) % 3 {
					case 0:
						op.value = registerValue{fmt.Sprintf("%s-value%d", space, wave), true}
						err = s.clients[i].Put(ctx, space, key, []byte(op.value.bytes))
					case 1:
						op.read = true
						var value []byte
						value, op.value.present, err = s.clients[i].Read(ctx, space, key)
						op.value.bytes = string(value)
					case 2:
						err = s.clients[i].Delete(ctx, space, key)
					}
					op.end = clock.Add(1)
					done <- observation{j, op, err}
				}()
			}
		}
		invoked.Wait()
		close(dispatch)
		for range cap(done) {
			seen := <-done
			if seen.err != nil {
				t.Fatalf("unexpected operation error during replay: %v", seen.err)
			}
			history[seen.space] = append(history[seen.space], seen.op)
		}
	}
	for i, space := range spaces {
		if !hasLegalOrder(history[i]) {
			t.Fatalf("no legal real-time order for %q: %+v", space, history[i])
		}
	}
	if s.faults.replayedApply.Load() == 0 {
		t.Fatal("no delayed Apply replay was delivered")
	}
}
