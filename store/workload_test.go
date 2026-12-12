package store

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var workloadProfiles = []string{
	"read-1", "read-8", "mixed-uniform", "mixed-skew", "large-overwrite",
	"churn", "isolation", "compact", "key-order",
}

type workloadConfig struct {
	attempts int
	seed     uint64
}

func readWorkloadConfig(t *testing.T) (workloadConfig, []string) {
	t.Helper()
	env := func(key, fallback string) string {
		if value, ok := os.LookupEnv(key); ok {
			return value
		}
		return fallback
	}
	attempts, err := strconv.Atoi(env("KNOT_WORKLOAD_ATTEMPTS", "40"))
	if err != nil || attempts < 40 || attempts > 400 || attempts%40 != 0 {
		t.Fatal("ATTEMPTS must be a multiple of 40 between 40 and 400")
	}
	seed, err := strconv.ParseUint(env("KNOT_WORKLOAD_SEED", "42"), 10, 64)
	if err != nil {
		t.Fatalf("SEED must be an unsigned 64-bit integer: %v", err)
	}
	names := env("KNOT_WORKLOAD_PROFILES", "all")
	profiles := workloadProfiles
	if names != "all" {
		profiles = strings.Split(names, ",")
		seen := make(map[string]bool)
		for i, name := range profiles {
			name = strings.TrimSpace(name)
			if !slices.Contains(workloadProfiles, name) || seen[name] {
				t.Fatalf("unknown or repeated profile %q; choose from %s", name, strings.Join(workloadProfiles, ","))
			}
			seen[name] = true
			profiles[i] = name
		}
	}
	return workloadConfig{attempts, seed}, profiles
}

type workloadFixture struct {
	stores  *testStores
	config  workloadConfig
	profile string
	keys    int
	size    int
}

func TestWorkloadScenarios(t *testing.T) {
	if os.Getenv("KNOT_RUN_WORKLOADS") != "1" {
		t.Skip("run with benchmarks/run-workloads.sh")
	}
	cfg, profiles := readWorkloadConfig(t)
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			f := workloadFixture{stores: startTestStores(t), config: cfg, profile: profile, keys: workloadKeys, size: workloadSmall}
			switch profile {
			case "large-overwrite":
				f.keys, f.size = 4, workloadLarge
			case "churn":
				f.keys = 0
			}
			state := newWorkloadCorpus(cfg.seed, f.keys, f.size)
			f.seed(t, state)
			// Warm each single-endpoint client outside the measurement window.
			first := workloadCorpusKey(0, 0)
			for member := range f.stores.clients {
				f.mustCall(t, member, workloadCall{method: workloadRead, key: first, value: state[first]})
			}
			if profile == "isolation" {
				f.isolate(t, state)
				return
			}
			var plan workloadPlan
			mode := ""
			switch profile {
			case "read-1":
				plan = newReadPlan(cfg.seed, cfg.attempts, 1, state)
			case "read-8":
				plan = newReadPlan(cfg.seed, cfg.attempts, 8, state)
			default:
				plan = newMutationPlan(profile, cfg.seed, cfg.attempts, f.size, state)
				switch profile {
				case "compact":
					mode = "ordinary"
				case "key-order":
					mode = profile
				}
			}
			f.runPhase(t, "load", plan, []int{0, 1, 2}, mode)
			if profile == "churn" {
				f.verifyChurn(t, plan.final)
			}
			f.verifyState(t, plan.final, []int{0, 1, 2})
		})
	}
}

func (f workloadFixture) seed(t *testing.T, state workloadState) {
	t.Helper()
	for i, key := range workloadStateKeys(state) {
		f.mustCall(t, i%len(f.stores.clients), workloadCall{method: workloadPut, key: key, value: state[key]})
	}
}

func (f workloadFixture) mustCall(t *testing.T, endpoint int, call workloadCall) {
	t.Helper()
	if err := invokeWorkload(t.Context(), f.stores.clients[endpoint], call); err != nil {
		t.Fatalf("%s via Store %d on %s/%s: %v", call.method, endpoint, call.key.space, call.key.name, err)
	}
}

func (f workloadFixture) verifyState(t *testing.T, state workloadState, endpoints []int) {
	t.Helper()
	for i, key := range workloadStateKeys(state) {
		f.mustCall(t, endpoints[i%len(endpoints)], workloadCall{method: workloadRead, key: key, value: state[key]})
	}
}

func (f workloadFixture) verifyChurn(t *testing.T, state workloadState) {
	t.Helper()
	for _, key := range workloadStateKeys(state) {
		tombstones := 0
		for member := range f.stores.nodes {
			entry := f.sample(t, member, key)
			if entry.Tag > 0 && !entry.Present {
				tombstones++
			}
		}
		if tombstones < 2 {
			t.Fatalf("churn key %s/%s has only %d installed tombstones", key.space, key.name, tombstones)
		}
	}
}
