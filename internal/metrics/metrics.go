// Package metrics wires Prometheus instrumentation for the server.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Sub-millisecond buckets: the targets are p99 < 2ms server time.
var latencyBuckets = []float64{
	.00005, .0001, .00025, .0005, .00075, .001, .0015, .002, .003, .005, .01, .025, .05, .1, .25, .5, 1, 5, 30, 60,
}

type Metrics struct {
	reg       *prometheus.Registry
	requests  *prometheus.HistogramVec
	commit    prometheus.Histogram
	batchCmds prometheus.Histogram
	events    prometheus.Counter
	commitErr prometheus.Counter
}

func New(openWorkspaces func() int) *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		reg: reg,
		requests: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "cutie_http_request_duration_seconds", Help: "HTTP request latency by route.", Buckets: latencyBuckets,
		}, []string{"route", "code"}),
		commit: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "cutie_commit_duration_seconds", Help: "Apply + durable commit time per group commit.", Buckets: latencyBuckets,
		}),
		batchCmds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "cutie_commit_batch_commands", Help: "Commands per group commit.", Buckets: prometheus.ExponentialBuckets(1, 2, 10),
		}),
		events:    prometheus.NewCounter(prometheus.CounterOpts{Name: "cutie_events_total", Help: "Committed events."}),
		commitErr: prometheus.NewCounter(prometheus.CounterOpts{Name: "cutie_commit_errors_total", Help: "Failed commits (tenant poisoned)."}),
	}
	reg.MustRegister(m.requests, m.commit, m.batchCmds, m.events, m.commitErr,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "cutie_open_workspaces", Help: "Workspaces loaded in memory."},
			func() float64 { return float64(openWorkspaces()) }))
	return m
}

func (m *Metrics) ObserveRequest(route string, status int, d time.Duration) {
	m.requests.WithLabelValues(route, strconv.Itoa(status)).Observe(d.Seconds())
}

func (m *Metrics) ObserveCommit(cmds, events int, d time.Duration, err error) {
	if err != nil {
		m.commitErr.Inc()
		return
	}
	m.commit.Observe(d.Seconds())
	m.batchCmds.Observe(float64(cmds))
	m.events.Add(float64(events))
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{})
}
