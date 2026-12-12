package store

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
)

const (
	workloadSmall = 1 << 10
	workloadLarge = 64 << 10
	workloadKeys  = 16
)

var workloadSpaces = [...]string{"load-a", "load-b"}

type workloadMethod string

const (
	workloadRead   workloadMethod = "read"
	workloadPut    workloadMethod = "put"
	workloadDelete workloadMethod = "delete"
)

type workloadKey struct{ space, name string }

type workloadState map[workloadKey][]byte

type workloadCall struct {
	slot   int
	method workloadMethod
	key    workloadKey
	value  []byte
	hot    bool
}

type workloadPlan struct {
	lanes [][]workloadCall
	final workloadState
}

func workloadCorpusKey(space, index int) workloadKey {
	return workloadKey{workloadSpaces[space], fmt.Sprintf("key-%03d", index)}
}

func workloadPayload(rng *rand.Rand, size int, marker uint64) []byte {
	value := make([]byte, size)
	for i := 0; i < len(value); i += 8 {
		binary.LittleEndian.PutUint64(value[i:], rng.Uint64())
	}
	binary.LittleEndian.PutUint64(value, marker)
	return value
}

func newWorkloadCorpus(seed uint64, keys, size int) workloadState {
	state := make(workloadState)
	rng := rand.New(rand.NewPCG(seed, 0))
	for space := range workloadSpaces {
		for i := range keys {
			state[workloadCorpusKey(space, i)] = workloadPayload(rng, size, uint64(space*keys+i))
		}
	}
	return state
}

func newReadPlan(seed uint64, attempts, workers int, state workloadState) workloadPlan {
	plan := workloadPlan{lanes: make([][]workloadCall, workers), final: state}
	rng := rand.New(rand.NewPCG(seed, 1))
	for i := range attempts {
		space := (i + int(seed%2)) % len(workloadSpaces)
		key := workloadCorpusKey(space, rng.IntN(workloadKeys))
		plan.lanes[i%workers] = append(plan.lanes[i%workers], workloadCall{
			slot: i, method: workloadRead, key: key, value: state[key],
		})
	}
	return plan
}

func newMutationPlan(profile string, seed uint64, attempts, size int, state workloadState) workloadPlan {
	const workers = 4
	plan := workloadPlan{lanes: make([][]workloadCall, workers), final: maps.Clone(state)}
	for lane := range workers {
		rng := rand.New(rand.NewPCG(seed, uint64(lane)+1))
		mix := []workloadMethod{
			workloadRead, workloadRead, workloadRead, workloadRead, workloadRead,
			workloadRead, workloadRead, workloadPut, workloadPut, workloadDelete,
		}
		for j := range attempts / workers {
			call := workloadCall{slot: lane + workers*j, method: workloadPut}
			space := (j + lane) % len(workloadSpaces)
			switch profile {
			case "large-overwrite":
				call.key = workloadCorpusKey(space, lane)
			case "churn":
				pair := j / 2
				call.key = workloadCorpusKey((lane+pair)%len(workloadSpaces), lane+workers*pair)
				if j%2 == 1 {
					call.method = workloadDelete
				}
			default:
				if j%len(mix) == 0 {
					rng.Shuffle(len(mix), func(i, k int) { mix[i], mix[k] = mix[k], mix[i] })
				}
				bucket, cold := rng.IntN(4), 1+rng.IntN(3)
				if profile == "mixed-skew" {
					bucket = 0
					if j%len(mix) == 0 {
						bucket = cold
					}
				}
				call.method = mix[j%len(mix)]
				call.hot = bucket == 0
				call.key = workloadCorpusKey(space, lane+workers*bucket)
			}
			switch call.method {
			case workloadRead:
				call.value = plan.final[call.key]
			case workloadPut:
				call.value = workloadPayload(rng, size, 1<<63|uint64(call.slot))
				plan.final[call.key] = call.value
			case workloadDelete:
				plan.final[call.key] = nil
			}
			plan.lanes[lane] = append(plan.lanes[lane], call)
		}
	}
	return plan
}

func workloadStateKeys(state workloadState) []workloadKey {
	keys := slices.Collect(maps.Keys(state))
	slices.SortFunc(keys, func(a, b workloadKey) int {
		if order := cmp.Compare(a.space, b.space); order != 0 {
			return order
		}
		return cmp.Compare(a.name, b.name)
	})
	return keys
}

func TestWorkloadMatchedPlans(t *testing.T) {
	const seed, attempts = 42, 40
	state := newWorkloadCorpus(seed, workloadKeys, workloadSmall)
	serial := newReadPlan(seed, attempts, 1, state)
	concurrent := newReadPlan(seed, attempts, 8, state)
	for _, lane := range concurrent.lanes {
		for _, call := range lane {
			want := serial.lanes[0][call.slot]
			if call.key != want.key || !bytes.Equal(call.value, want.value) {
				t.Fatalf("read slot %d depends on worker count", call.slot)
			}
		}
	}
	uniform := newMutationPlan("mixed-uniform", seed, attempts, workloadSmall, state)
	skew := newMutationPlan("mixed-skew", seed, attempts, workloadSmall, state)
	cold := make(map[string]int)
	for i, lane := range skew.lanes {
		for j, call := range lane {
			control := uniform.lanes[i][j]
			if call.slot != control.slot || call.method != control.method || call.key.space != control.key.space ||
				call.method == workloadPut && !bytes.Equal(call.value, control.value) {
				t.Fatalf("skew changed a control input at slot %d", call.slot)
			}
			if !call.hot {
				cold[call.key.space]++
			}
		}
	}
	for _, space := range workloadSpaces {
		if cold[space] != attempts/20 {
			t.Fatalf("skew is missing matched cold traffic in %s: %v", space, cold)
		}
	}
}
