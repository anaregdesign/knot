package store

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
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
		op  historyOperation
		err error
	}
	var clock atomic.Uint64
	key := []byte{1, 2, 0}
	var history []historyOperation
	for wave := range 4 {
		start := make(chan struct{})
		done := make(chan observation, 3)
		for i := range 3 {
			go func() {
				<-start
				op := historyOperation{start: clock.Add(1)}
				var err error
				switch (i + wave) % 3 {
				case 0:
					op.value = registerValue{fmt.Sprintf("value%d", wave), true}
					err = s.clients[i].Put(ctx, "history", key, []byte(op.value.bytes))
				case 1:
					op.read = true
					var value []byte
					value, op.value.present, err = s.clients[i].Read(ctx, "history", key)
					op.value.bytes = string(value)
				case 2:
					err = s.clients[i].Delete(ctx, "history", key)
				}
				op.end = clock.Add(1)
				done <- observation{op, err}
			}()
		}
		close(start)
		for range 3 {
			seen := <-done
			if seen.err != nil {
				t.Fatalf("unexpected operation error during replay: %v", seen.err)
			}
			history = append(history, seen.op)
		}
	}
	if !hasLegalOrder(history) {
		t.Fatalf("no legal real-time order for %+v", history)
	}
}
