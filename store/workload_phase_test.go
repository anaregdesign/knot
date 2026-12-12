package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anaregdesign/knot/sdk"
)

const workloadCallBudget = 4 * time.Second

type workloadSample struct {
	call       workloadCall
	begin, end time.Time
	err        error
}

type workloadOperations struct {
	Samples    int   `json:"samples"`
	Success    int   `json:"success"`
	FailedRead int   `json:"failed_read"`
	Rejected   int   `json:"rejected"`
	Unknown    int   `json:"unknown"`
	P99NS      int64 `json:"p99_ns"`
}

type workloadReport struct {
	Profile       string                                `json:"profile"`
	Phase         string                                `json:"phase"`
	Seed          uint64                                `json:"seed"`
	Workers       int                                   `json:"workers"`
	PeakInFlight  int                                   `json:"peak_in_flight"`
	StoreIDs      []int                                 `json:"store_ids"`
	Parallelism   int                                   `json:"gomaxprocs"`
	Attempts      int                                   `json:"attempts"`
	SeedKeys      int                                   `json:"seed_keys_per_keyspace"`
	DistinctKeys  map[string]int                        `json:"distinct_keys"`
	ValueBytes    int                                   `json:"value_bytes"`
	HotAttempts   int                                   `json:"hot_attempts"`
	ElapsedNS     int64                                 `json:"elapsed_ns"`
	AttemptsPerS  float64                               `json:"attempts_per_s"`
	SuccessesPerS float64                               `json:"successes_per_s"`
	Operations    map[workloadMethod]workloadOperations `json:"operations"`
	Metrics       map[string]float64                    `json:"metrics"`
	Checkpoint    string                                `json:"checkpoint,omitempty"`
	Overlapped    int                                   `json:"checkpoint_overlapped_calls,omitempty"`
}

func logWorkload(t *testing.T, report any) {
	t.Helper()
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("KNOT_WORKLOAD %s", data)
}

func checkedWorkloadRead(ctx context.Context, client *sdk.Client, key workloadKey, want []byte) error {
	value, present, err := client.Read(ctx, key.space, []byte(key.name))
	if err != nil {
		return err
	}
	if present != (want != nil) || !bytes.Equal(value, want) {
		return fmt.Errorf("read %s/%s got present=%t, %d bytes; want present=%t, %d bytes (exact payload checked)",
			key.space, key.name, present, len(value), want != nil, len(want))
	}
	return nil
}

func invokeWorkload(ctx context.Context, client *sdk.Client, call workloadCall) error {
	ctx, cancel := context.WithTimeout(ctx, workloadCallBudget)
	defer cancel()
	switch call.method {
	case workloadRead:
		return checkedWorkloadRead(ctx, client, call.key, call.value)
	case workloadPut:
		return client.Put(ctx, call.key.space, []byte(call.key.name), call.value)
	case workloadDelete:
		return client.Delete(ctx, call.key.space, []byte(call.key.name))
	default:
		return fmt.Errorf("unknown workload method %q", call.method)
	}
}

type workloadCheckpoint struct {
	begin, end time.Time
	ran        bool
	err        error
}

func (f workloadFixture) runPhase(t *testing.T, name string, plan workloadPlan, endpoints []int, mode string) {
	t.Helper()
	before := snapshotBenchMetrics(t, f.stores)
	ctx := t.Context()
	samples := make([]workloadSample, f.config.attempts)
	start := make(chan struct{})
	firstCall := make(chan struct{})
	var ready, finished sync.WaitGroup
	ready.Add(len(plan.lanes))
	for _, calls := range plan.lanes {
		finished.Go(func() {
			ready.Done()
			<-start
			for _, call := range calls {
				client := f.stores.clients[endpoints[call.slot%len(endpoints)]]
				begin := time.Now()
				if call.slot == 0 {
					close(firstCall)
				}
				err := invokeWorkload(ctx, client, call)
				samples[call.slot] = workloadSample{call, begin, time.Now(), err}
			}
		})
	}
	var checkpoint workloadCheckpoint
	var checkpointDone chan workloadCheckpoint
	if mode != "" {
		checkpointDone = make(chan workloadCheckpoint, 1)
		go func() {
			<-firstCall
			begin := time.Now()
			ran, err := f.stores.nodes[0].tryCompact(ctx, mode, 0)
			checkpointDone <- workloadCheckpoint{begin, time.Now(), ran, err}
		}()
	}
	ready.Wait()
	started := time.Now()
	close(start)
	finished.Wait()
	elapsed := time.Since(started)
	if checkpointDone != nil {
		checkpoint = <-checkpointDone
	}
	after := snapshotBenchMetrics(t, f.stores)

	report := workloadReport{
		Profile: f.profile, Phase: name, Seed: f.config.seed, Parallelism: runtime.GOMAXPROCS(0),
		SeedKeys: f.keys, ValueBytes: f.size, Checkpoint: mode, ElapsedNS: elapsed.Nanoseconds(), StoreIDs: endpoints,
		Operations: make(map[workloadMethod]workloadOperations), Metrics: make(map[string]float64),
	}
	for _, lane := range plan.lanes {
		if len(lane) != 0 {
			report.Workers++
		}
	}
	firstError := report.summarize(t, samples, checkpoint)
	ordinary, keyOrder := benchMetricDeltas(t, before, after, func(value float64, unit string) {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 ||
			(strings.HasSuffix(unit, "-n") && math.Trunc(value) != value) {
			t.Fatalf("invalid %s observation: %g", unit, value)
		}
		report.Metrics[unit] = value
	})
	logWorkload(t, report)
	if firstError != nil {
		t.Fatal(firstError)
	}
	report.checkCoverage(t)
	if mode == "" {
		if ordinary != 0 || keyOrder != 0 {
			t.Fatal("unexpected explicit checkpoint outside a maintenance phase")
		}
	} else if checkpoint.err != nil || !checkpoint.ran || report.Overlapped == 0 ||
		(mode == "ordinary" && (ordinary != 1 || keyOrder != 0)) ||
		(mode == "key-order" && (keyOrder != 1 || ordinary != 0)) {
		t.Fatalf("checkpoint %s: ran=%t, overlapping calls=%d, observations=%g/%g, err=%v",
			mode, checkpoint.ran, report.Overlapped, ordinary, keyOrder, checkpoint.err)
	}
}

func (r *workloadReport) summarize(t *testing.T, samples []workloadSample, checkpoint workloadCheckpoint) error {
	t.Helper()
	type boundary struct {
		at  time.Time
		add int
	}
	var firstError error
	latencies := make(map[workloadMethod][]time.Duration)
	seen := make(map[workloadKey]bool)
	boundaries := make([]boundary, 0, 2*len(samples))
	successes := 0
	for i, s := range samples {
		if !s.begin.Before(s.end) || s.call.slot != i {
			t.Fatalf("missing or invalid sample at slot %d", i)
		}
		seen[s.call.key] = true
		if s.call.hot {
			r.HotAttempts++
		}
		if s.begin.Before(checkpoint.end) && checkpoint.begin.Before(s.end) {
			r.Overlapped++
		}
		boundaries = append(boundaries, boundary{s.begin, 1}, boundary{s.end, -1})
		method := s.call.method
		latencies[method] = append(latencies[method], s.end.Sub(s.begin))
		count := r.Operations[method]
		count.Samples++
		var mutation *sdk.MutationError
		switch {
		case s.err == nil:
			count.Success++
			successes++
		case method == workloadRead:
			count.FailedRead++
		case errors.As(s.err, &mutation) && !mutation.Unknown:
			count.Rejected++
		default:
			count.Unknown++
		}
		if s.err != nil && firstError == nil {
			firstError = fmt.Errorf("%s slot %d (%s/%s): %w", method, i, s.call.key.space, s.call.key.name, s.err)
		}
		r.Operations[method] = count
	}

	r.DistinctKeys = make(map[string]int)
	for key := range seen {
		r.DistinctKeys[key.space]++
	}
	slices.SortFunc(boundaries, func(a, b boundary) int {
		if order := a.at.Compare(b.at); order != 0 {
			return order
		}
		return a.add - b.add
	})
	active := 0
	for _, event := range boundaries {
		active += event.add
		r.PeakInFlight = max(r.PeakInFlight, active)
	}
	for method, values := range latencies {
		slices.Sort(values)
		count := r.Operations[method]
		count.P99NS = values[len(values)-len(values)/100-1].Nanoseconds()
		if count.Samples != len(values) || count.Success+count.FailedRead+count.Rejected+count.Unknown != len(values) ||
			count.P99NS <= 0 || count.P99NS > r.ElapsedNS {
			t.Fatalf("invalid %s outcomes or p99: %+v", method, count)
		}
		r.Operations[method] = count
	}
	r.Attempts = len(samples)
	seconds := time.Duration(r.ElapsedNS).Seconds()
	r.AttemptsPerS = float64(r.Attempts) / seconds
	r.SuccessesPerS = float64(successes) / seconds
	return firstError
}

func (r workloadReport) checkCoverage(t *testing.T) {
	t.Helper()
	total := r.Attempts
	workers := 4
	switch r.Profile {
	case "read-1":
		workers = 1
	case "read-8":
		workers = 8
	}
	reads, puts, deletes := total, 0, 0
	switch {
	case r.Profile == "large-overwrite":
		reads, puts = 0, total
	case r.Profile == "churn":
		reads, puts, deletes = 0, total/2, total/2
	case r.Phase == "majority" || r.Profile == "mixed-uniform" || r.Profile == "mixed-skew" || r.Checkpoint != "":
		reads, puts, deletes = 7*total/10, 2*total/10, total/10
	}
	if r.Operations[workloadRead].Samples != reads || r.Operations[workloadPut].Samples != puts ||
		r.Operations[workloadDelete].Samples != deletes {
		t.Fatalf("wrong operation mix: %+v", r.Operations)
	}
	keys := 0
	for _, space := range workloadSpaces {
		count := r.DistinctKeys[space]
		if count == 0 || r.SeedKeys > 0 && count > r.SeedKeys {
			t.Fatalf("unexpected key coverage for %s: %d keys", space, count)
		}
		keys += count
	}
	if r.Profile == "mixed-skew" && r.HotAttempts != 9*total/10 ||
		r.Profile == "churn" && keys != total/2 ||
		r.Profile == "large-overwrite" && keys != r.SeedKeys*len(workloadSpaces) {
		t.Fatalf("unexpected locality or churn: %d hot attempts, %d keys for %s", r.HotAttempts, keys, r.Profile)
	}
	if r.Workers != workers || r.PeakInFlight < min(r.Workers, 2) || r.PeakInFlight > r.Workers {
		t.Fatalf("requested/observed concurrency disagrees: want %d workers, got %d, peak %d", workers, r.Workers, r.PeakInFlight)
	}
	apply := r.Metrics["quorum-apply-n"]
	if r.Metrics["quorum-query-n"] != float64(total) || apply < float64(puts+deletes) || apply > float64(total) ||
		r.Metrics["tarp-get-n"] < float64(total) || puts+deletes > 0 && r.Metrics["tarp-put-n"] == 0 {
		t.Fatalf("phase/store metrics disagree with completed operations: %v", r.Metrics)
	}
}
