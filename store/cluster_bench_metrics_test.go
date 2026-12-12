package store

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

const (
	cacheHits  = "knot_tarp_cache_hits_total"
	cacheMiss  = "knot_tarp_cache_misses_total"
	unlinked   = "knot_tarp_automatic_unlinked_bytes_total"
	quorumWait = "knot_quorum_wait_seconds"
	tarpCall   = "knot_tarp_call_seconds"
	checkpoint = "knot_explicit_compact_seconds"
)

type benchMetrics [3]map[string]float64

func snapshotBenchMetrics(b testing.TB, stores *testStores) benchMetrics {
	b.Helper()
	var snapshot benchMetrics
	for i, n := range stores.nodes {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Accept", "text/plain; version=0.0.4")
		n.metrics.Handler().ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			b.Fatalf("replica %d metrics: HTTP %d", i, res.Code)
		}
		snapshot[i] = make(map[string]float64)
		for line := range strings.Lines(res.Body.String()) {
			fields := strings.Fields(line)
			if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
				continue
			}
			if len(fields) != 2 {
				b.Fatalf("replica %d: malformed metric %q", i, line)
			}
			value, err := strconv.ParseFloat(fields[1], 64)
			if err != nil || value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
				b.Fatalf("replica %d: invalid metric %q", i, line)
			}
			if _, exists := snapshot[i][fields[0]]; exists {
				b.Fatalf("replica %d: duplicate metric %q", i, fields[0])
			}
			snapshot[i][fields[0]] = value
		}
		for _, counter := range []string{cacheHits, cacheMiss, unlinked} {
			if _, ok := snapshot[i][counter]; !ok {
				b.Fatalf("replica %d: missing metric %s", i, counter)
			}
		}
	}
	return snapshot
}

func reportBenchMetrics(b *testing.B, before, after benchMetrics, compacted bool) {
	b.Helper()
	ordinary, keyOrder := benchMetricDeltas(b, before, after, b.ReportMetric)
	if compacted && ordinary+keyOrder != 1 || !compacted && ordinary+keyOrder != 0 {
		b.Fatalf("checkpoint observations disagree with the fixture: ordinary=%g, key-order=%g", ordinary, keyOrder)
	}
}

func benchMetricDeltas(b testing.TB, before, after benchMetrics, report func(float64, string)) (float64, float64) {
	b.Helper()
	delta := func(series string) float64 {
		b.Helper()
		var sum float64
		for i := range before {
			start, end := before[i][series], after[i][series]
			if end < start {
				b.Fatalf("replica %d: metric %s decreased from %g to %g", i, series, start, end)
			}
			sum += end - start
		}
		return sum
	}
	histogram := func(unit, name, labels string) float64 {
		b.Helper()
		count := delta(name + "_count" + labels)
		seconds := delta(name + "_sum" + labels)
		report(count, unit+"-n")
		if count > 0 {
			report(seconds*1e6/count, unit+"-us")
		}
		return count
	}
	for _, phase := range []string{"query", "apply"} {
		histogram("quorum-"+phase, quorumWait, `{phase="`+phase+`"}`)
	}
	for _, op := range []string{"get", "put", "scan"} {
		histogram("tarp-"+op, tarpCall, `{operation="`+op+`"}`)
	}
	hits, misses := delta(cacheHits), delta(cacheMiss)
	report(hits, "lru-hit-n")
	report(misses, "lru-miss-n")
	report(delta(unlinked), "auto-unlinked-B")
	ordinary := histogram("ordinary-checkpoint", checkpoint, `{mode="ordinary",outcome="success"}`)
	keyOrder := histogram("key-order-checkpoint", checkpoint, `{mode="key-order",outcome="success"}`)
	return ordinary, keyOrder
}
