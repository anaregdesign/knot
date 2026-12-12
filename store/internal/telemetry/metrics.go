package telemetry

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Metrics struct {
	registry    *prometheus.Registry
	quorum      *prometheus.HistogramVec
	storage     *prometheus.HistogramVec
	checkpoints *prometheus.HistogramVec
}

func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		quorum: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "knot_quorum_wait_seconds", Help: "Time waiting for a quorum phase.",
		}, []string{"phase"}),
		storage: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "knot_tarp_call_seconds", Help: "Time in local Tarp operations.",
		}, []string{"operation"}),
		checkpoints: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "knot_explicit_compact_seconds", Help: "Elapsed time of attempted explicit checkpoints.",
		}, []string{"mode", "outcome"}),
	}
	m.registry.MustRegister(m.quorum, m.storage, m.checkpoints)
	return m
}

func (m *Metrics) Quorum(phase string, elapsed time.Duration) {
	m.quorum.WithLabelValues(phase).Observe(elapsed.Seconds())
}

func (m *Metrics) Storage(operation string, elapsed time.Duration) {
	m.storage.WithLabelValues(operation).Observe(elapsed.Seconds())
}

func (m *Metrics) Compact(mode, outcome string, elapsed time.Duration) {
	m.checkpoints.WithLabelValues(mode, outcome).Observe(elapsed.Seconds())
}

func (m *Metrics) Engine(cache func() (uint64, uint64), reclaimed func() uint64) {
	m.registry.MustRegister(
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "knot_tarp_cache_hits_total", Help: "Tarp value cache hits since Open.",
		}, func() float64 { hits, _ := cache(); return float64(hits) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "knot_tarp_cache_misses_total", Help: "Tarp value cache misses since Open.",
		}, func() float64 { _, misses := cache(); return float64(misses) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "knot_tarp_automatic_unlinked_bytes_total", Help: "Bytes unlinked by Tarp automatic compaction since Open.",
		}, func() float64 { return float64(reclaimed()) }),
	)
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}
