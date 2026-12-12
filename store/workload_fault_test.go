package store

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/anaregdesign/knot/sdk"
	"github.com/anaregdesign/knot/store/internal/core"
)

type workloadRecovery struct {
	Profile          string `json:"profile"`
	Phase            string `json:"phase"`
	Seed             uint64 `json:"seed"`
	MinorityReadFail int    `json:"minority_failed_reads"`
	MinorityRejected int    `json:"minority_rejected_puts"`
	Unknown          int    `json:"unknown_puts"`
	UnknownAttempts  int64  `json:"unknown_put_rpc_attempts"`
	PassiveNS        int64  `json:"passive_ns"`
	ValueTag         uint64 `json:"value_tag"`
	OldTag           uint64 `json:"superseded_tag"`
	TombstoneTag     uint64 `json:"tombstone_tag"`
}

func (f workloadFixture) isolate(t *testing.T, initial workloadState) {
	t.Helper()
	const minority = 2
	ctx, s, cfg := t.Context(), f.stores, f.config
	tombstone := workloadKey{workloadSpaces[0], "probe-tombstone"}
	value := workloadKey{workloadSpaces[1], "probe-value"}
	oldValue := bytes.Repeat([]byte{0x12}, f.size)
	newValue := bytes.Repeat([]byte{0x34}, f.size)
	f.mustCall(t, 0, workloadCall{method: workloadPut, key: tombstone, value: oldValue})
	var previous core.Entry
	await(t, "probe value on the future minority", func() bool {
		previous = f.sample(t, minority, tombstone)
		return previous.Tag > 0 && previous.Present && bytes.Equal(previous.Value, oldValue)
	})

	f.runPhase(t, "steady", newReadPlan(cfg.seed, cfg.attempts, 4, initial), []int{0, 1, 2}, "")
	s.faults.isolated.Store(minority + 1)
	majority := newMutationPlan("mixed-uniform", cfg.seed, cfg.attempts, f.size, initial)
	f.runPhase(t, "majority", majority, []int{0, 1}, "")
	f.verifyState(t, majority.final, []int{0, 1})

	read := workloadCall{method: workloadRead, key: tombstone, value: oldValue}
	if err := invokeWorkload(ctx, s.clients[minority], read); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("isolated read: want unavailable, got %v", err)
	}
	f.checkFailedPut(t, minority, "rejected-control", newValue, false)
	f.mustCall(t, 0, workloadCall{method: workloadPut, key: value, value: newValue})
	f.mustCall(t, 1, workloadCall{method: workloadDelete, key: tombstone})

	wantValue, wantTombstone := f.sample(t, 0, value), f.sample(t, 1, tombstone)
	if wantValue.Tag == 0 || !wantValue.Present || !bytes.Equal(wantValue.Value, newValue) ||
		wantTombstone.Tag <= previous.Tag || wantTombstone.Present || len(wantTombstone.Value) != 0 ||
		!f.sample(t, 1, value).Equal(wantValue) || !f.sample(t, 0, tombstone).Equal(wantTombstone) {
		t.Fatalf("majority did not install the new value and tombstone: tags %d/%d, previous %d",
			wantValue.Tag, wantTombstone.Tag, previous.Tag)
	}
	if got := f.sample(t, minority, value); got.Tag != 0 || got.Present ||
		!f.sample(t, minority, tombstone).Equal(previous) {
		t.Fatalf("isolated state changed before reconnect: value tag %d", got.Tag)
	}

	s.faults.loseApply.Store(true)
	attempts := f.checkFailedPut(t, 0, "unknown-control", newValue, true)
	s.faults.loseApply.Store(false)
	started := time.Now()
	s.faults.isolated.Store(0)
	await(t, "passive original-tag recovery of the value and tombstone", func() bool {
		return f.sample(t, minority, value).Equal(wantValue) &&
			f.sample(t, minority, tombstone).Equal(wantTombstone)
	})
	logWorkload(t, workloadRecovery{
		Profile: f.profile, Phase: "passive-recovery", Seed: cfg.seed,
		MinorityReadFail: 1, MinorityRejected: 1, Unknown: 1, UnknownAttempts: attempts,
		PassiveNS: time.Since(started).Nanoseconds(), ValueTag: wantValue.Tag,
		OldTag: previous.Tag, TombstoneTag: wantTombstone.Tag,
	})

	// Repair can finish before the restored member's outbound cooldown ends.
	await(t, "restored read quorum", func() bool {
		err := invokeWorkload(ctx, s.clients[minority], workloadCall{method: workloadRead, key: value, value: newValue})
		if connect.CodeOf(err) == connect.CodeUnavailable {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		return true
	})
	f.mustCall(t, minority, workloadCall{method: workloadRead, key: tombstone})
	f.runPhase(t, "restored", newReadPlan(cfg.seed, cfg.attempts, 4, majority.final), []int{minority}, "")
	f.verifyState(t, majority.final, []int{0, 1, 2})
}

func (f workloadFixture) sample(t *testing.T, member int, key workloadKey) core.Entry {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), workloadCallBudget)
	defer cancel()
	entry, err := f.stores.nodes[member].db.Sample(ctx, core.Key{Space: key.space, Bytes: []byte(key.name)})
	if err != nil {
		t.Fatalf("local sample Store %d %s/%s: %v", member, key.space, key.name, err)
	}
	return entry
}

func (f workloadFixture) checkFailedPut(t *testing.T, member int, name string, value []byte, unknown bool) int64 {
	t.Helper()
	faults := &f.stores.faults
	before := faults.putCalls.Load()
	call := workloadCall{method: workloadPut, key: workloadKey{workloadSpaces[0], name}, value: value}
	err := invokeWorkload(t.Context(), f.stores.clients[member], call)
	attempts := faults.putCalls.Load() - before
	var outcome *sdk.MutationError
	if !errors.As(err, &outcome) || outcome.Unknown != unknown || attempts != 1 {
		t.Fatalf("control %s: expected unknown=%t from one mutation RPC, got %d RPCs, err=%v", name, unknown, attempts, err)
	}
	return attempts
}
