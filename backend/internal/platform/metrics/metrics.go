// Package metrics exposes Prometheus metrics. Packages record into the exported collectors; the
// API serves them on a separate internal listener (METRICS_ADDR), never on the public one.
//
// Label values are always bounded (route patterns, enum values), never ids or user input.
package metrics

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const namespace = "callcenter"

// Registry holds every collector below plus the Go runtime and process collectors.
var Registry = prometheus.NewRegistry()

var factory = promauto.With(Registry)

var (
	HTTPRequests = factory.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "http_requests_total",
		Help: "HTTP requests by route pattern, method and status class."}, []string{"route", "method", "class"})
	HTTPDuration = factory.NewHistogramVec(prometheus.HistogramOpts{Namespace: namespace, Name: "http_request_duration_seconds",
		Help: "HTTP request duration by route pattern.", Buckets: prometheus.DefBuckets}, []string{"route"})

	CallsCreated = factory.NewCounter(prometheus.CounterOpts{Namespace: namespace, Name: "calls_created_total", Help: "Calls started from a widget."})
	CallsEnded   = factory.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "calls_ended_total",
		Help: "Calls that reached an end state, by end reason."}, []string{"reason"})
	Offers = factory.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "offers_total",
		Help: "Offers by outcome (offered, accepted, declined, timeout, cancelled, requeued)."}, []string{"outcome"})
	DispatchDuration = factory.NewHistogram(prometheus.HistogramOpts{Namespace: namespace, Name: "dispatch_pass_duration_seconds",
		Help: "Duration of one routing pass for a tenant.", Buckets: prometheus.DefBuckets})
	RoutingLastSweep = factory.NewGauge(prometheus.GaugeOpts{Namespace: namespace, Name: "routing_last_sweep_timestamp_seconds",
		Help: "Unix time of the last completed routing sweep; a stale value means routing is stuck."})

	Recordings = factory.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "recordings_total",
		Help: "Recordings by result (started, start_failed, ready, failed, failed_stale)."}, []string{"result"})
	RecordingBytes = factory.NewCounter(prometheus.CounterOpts{Namespace: namespace, Name: "recording_bytes_total", Help: "Bytes of finished recordings."})

	BillingWebhooks = factory.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "billing_webhook_events_total",
		Help: "Billing webhooks by provider, event type and result (ok, duplicate, invalid, error)."}, []string{"provider", "type", "result"})
	BillingPeriodCloses   = factory.NewCounter(prometheus.CounterOpts{Namespace: namespace, Name: "billing_period_closes_total", Help: "Billing periods closed."})
	BillingOverageCharges = factory.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "billing_overage_charges_total",
		Help: "Overage charges by result (succeeded, failed)."}, []string{"result"})
	BillingFallbacks = factory.NewCounter(prometheus.CounterOpts{Namespace: namespace, Name: "billing_fallbacks_to_free_total", Help: "Tenants moved to the free plan."})

	RateLimited = factory.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "rate_limit_rejections_total",
		Help: "Requests rejected with 429, by limiter."}, []string{"limiter"})
	ListenReconnects = factory.NewCounter(prometheus.CounterOpts{Namespace: namespace, Name: "notify_listener_reconnects_total",
		Help: "Reconnections of the Postgres LISTEN connection behind live updates."})
	BackgroundErrors = factory.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "background_errors_total",
		Help: "Errors in background jobs, by job."}, []string{"job"})
)

func init() {
	Registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// Handler serves the metrics in Prometheus text format.
func Handler() http.Handler { return promhttp.HandlerFor(Registry, promhttp.HandlerOpts{}) }

// StatusClass turns 404 into "4xx". 429 keeps its own class: throttling is the one client error
// operators alert on, and some limiters run inside handlers where no limiter name is available.
func StatusClass(status int) string {
	switch {
	case status == 429:
		return "429"
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	case status >= 300:
		return "3xx"
	default:
		return "2xx"
	}
}

// PoolStatter is the database pool, as far as metrics need to see it.
type PoolStatter interface{ PoolStats() *pgxpool.Stat }

// RegisterPool exposes connection pool usage, the first thing to look at when requests slow down.
func RegisterPool(p PoolStatter) {
	gauge := func(name, help string, value func(*pgxpool.Stat) float64) {
		factory.NewGaugeFunc(prometheus.GaugeOpts{Namespace: namespace, Name: name, Help: help}, func() float64 { return value(p.PoolStats()) })
	}
	gauge("db_pool_acquired_connections", "Connections in use.", func(s *pgxpool.Stat) float64 { return float64(s.AcquiredConns()) })
	gauge("db_pool_idle_connections", "Idle connections.", func(s *pgxpool.Stat) float64 { return float64(s.IdleConns()) })
	gauge("db_pool_max_connections", "Pool size limit.", func(s *pgxpool.Stat) float64 { return float64(s.MaxConns()) })
	gauge("db_pool_empty_acquires_total", "Times a request had to wait because no connection was free.", func(s *pgxpool.Stat) float64 { return float64(s.EmptyAcquireCount()) })
	gauge("db_pool_acquire_wait_seconds_total", "Total time spent waiting for a connection.", func(s *pgxpool.Stat) float64 { return s.AcquireDuration().Seconds() })
}

// callGauges reports live calls by status, read from the database at most every few seconds.
type callGauges struct {
	desc   *prometheus.Desc
	read   func(ctx context.Context) (map[string]int, error)
	mu     sync.Mutex
	at     time.Time
	cached map[string]int
}

const callGaugeTTL = 5 * time.Second

// RegisterCallGauges exposes callcenter_calls_live{status} (queued, ringing, active). The queue
// depth is the queued value. read runs when Prometheus scrapes, so it must be cheap.
func RegisterCallGauges(read func(ctx context.Context) (map[string]int, error)) {
	Registry.MustRegister(&callGauges{
		desc: prometheus.NewDesc(namespace+"_calls_live", "Calls in progress by status.", []string{"status"}, nil),
		read: read,
	})
}

func (c *callGauges) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }

func (c *callGauges) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	if time.Since(c.at) > callGaugeTTL {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if m, err := c.read(ctx); err == nil {
			c.cached, c.at = m, time.Now()
		}
		cancel()
	}
	cached := c.cached
	c.mu.Unlock()
	for _, status := range []string{"queued", "ringing", "active"} {
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(cached[status]), status)
	}
}
