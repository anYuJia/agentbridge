package operations

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds Prometheus-backed counters and gauges for AgentBridge operations.
// Labels are restricted to low-cardinality dimensions. Prompt, workspace, and
// session_id must never appear as metric labels.
type Metrics struct {
	requestsTotal     *prometheus.CounterVec
	requestDuration   *prometheus.HistogramVec
	streamEventsTotal *prometheus.CounterVec
	adapterHealth     *prometheus.GaugeVec
	sessionsTotal     prometheus.Gauge
	activeRequests    prometheus.Gauge
	gatherer          prometheus.Gatherer
}

// NewMetrics creates an isolated registry for one AgentBridge runtime. Avoiding
// the process-global registry makes repeated in-process server construction safe.
func NewMetrics() *Metrics {
	return NewMetricsWithRegisterer(prometheus.NewRegistry())
}

// NewMetricsWithRegisterer creates metrics on the given registerer (and uses it
// as gatherer when it implements prometheus.Gatherer). Prefer this in tests.
func NewMetricsWithRegisterer(reg prometheus.Registerer) *Metrics {
	factory := promauto.With(reg)
	m := &Metrics{
		requestsTotal: factory.NewCounterVec(
			prometheus.CounterOpts{
				Name: "agentbridge_requests_total",
				Help: "Total agent requests by agent, task_type, and status.",
			},
			[]string{"agent", "task_type", "status"},
		),
		requestDuration: factory.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "agentbridge_request_duration_seconds",
				Help:    "Request duration in seconds by agent and task_type.",
				Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0, 60.0},
			},
			[]string{"agent", "task_type"},
		),
		streamEventsTotal: factory.NewCounterVec(
			prometheus.CounterOpts{
				Name: "agentbridge_stream_events_total",
				Help: "Total stream events by agent and event type.",
			},
			[]string{"agent", "event_type"},
		),
		adapterHealth: factory.NewGaugeVec(
			prometheus.GaugeOpts{
				Name: "agentbridge_adapter_health",
				Help: "Adapter health status (1=healthy, 0=unhealthy).",
			},
			[]string{"agent"},
		),
		sessionsTotal: factory.NewGauge(
			prometheus.GaugeOpts{
				Name: "agentbridge_sessions_total",
				Help: "Total number of sessions stored.",
			},
		),
		activeRequests: factory.NewGauge(
			prometheus.GaugeOpts{
				Name: "agentbridge_active_requests",
				Help: "Current number of in-flight agent requests.",
			},
		),
	}
	if g, ok := reg.(prometheus.Gatherer); ok {
		m.gatherer = g
	} else {
		m.gatherer = prometheus.DefaultGatherer
	}
	return m
}

// IncRequest records one request with agent, task_type, and status labels.
func (m *Metrics) IncRequest(agent, taskType, status string) {
	m.requestsTotal.WithLabelValues(agent, taskType, status).Inc()
}

// RecordDuration observes a request duration in seconds.
func (m *Metrics) RecordDuration(agent, taskType string, seconds float64) {
	m.requestDuration.WithLabelValues(agent, taskType).Observe(seconds)
}

// IncStreamEvent records one stream event with agent and event_type labels.
func (m *Metrics) IncStreamEvent(agent, eventType string) {
	m.streamEventsTotal.WithLabelValues(agent, eventType).Inc()
}

// SetAdapterHealth sets the health gauge for an adapter.
func (m *Metrics) SetAdapterHealth(agent string, healthy bool) {
	if healthy {
		m.adapterHealth.WithLabelValues(agent).Set(1)
	} else {
		m.adapterHealth.WithLabelValues(agent).Set(0)
	}
}

// IncActiveRequests increments the active-requests gauge.
func (m *Metrics) IncActiveRequests() { m.activeRequests.Inc() }

// DecActiveRequests decrements the active-requests gauge.
func (m *Metrics) DecActiveRequests() { m.activeRequests.Dec() }

// SetSessionsTotal sets the sessions total gauge.
func (m *Metrics) SetSessionsTotal(n int64) { m.sessionsTotal.Set(float64(n)) }

// Handler returns an http.Handler that serves Prometheus metrics for this set.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.gatherer, promhttp.HandlerOpts{})
}
