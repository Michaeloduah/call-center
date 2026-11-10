package metrics

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func scrape(t *testing.T) string {
	t.Helper()
	w := httptest.NewRecorder()
	Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	if w.Code != 200 {
		t.Fatalf("scrape status %d", w.Code)
	}
	return w.Body.String()
}

func TestCollectorsAreExposedWithBoundedLabels(t *testing.T) {
	HTTPRequests.WithLabelValues("GET /v1/calls/{id}", "GET", StatusClass(404)).Inc()
	CallsEnded.WithLabelValues("agent_ended").Inc()
	RateLimited.WithLabelValues("widget_config").Inc()

	out := scrape(t)
	for _, want := range []string{
		`callcenter_http_requests_total{class="4xx",method="GET",route="GET /v1/calls/{id}"} 1`,
		`callcenter_calls_ended_total{reason="agent_ended"} 1`,
		`callcenter_rate_limit_rejections_total{limiter="widget_config"} 1`,
		"go_goroutines",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("scrape is missing %q", want)
		}
	}
}

func TestStatusClass(t *testing.T) {
	for status, want := range map[int]string{200: "2xx", 204: "2xx", 302: "3xx", 404: "4xx", 429: "429", 503: "5xx"} {
		if got := StatusClass(status); got != want {
			t.Errorf("StatusClass(%d) = %s, want %s", status, got, want)
		}
	}
}

func TestCallGaugesReadLiveCountsAndCacheThem(t *testing.T) {
	reads := 0
	RegisterCallGauges(func(context.Context) (map[string]int, error) {
		reads++
		return map[string]int{"queued": 3, "active": 2}, nil
	})
	out := scrape(t)
	scrape(t) // within the cache window: no second database read
	for _, want := range []string{`callcenter_calls_live{status="queued"} 3`, `callcenter_calls_live{status="ringing"} 0`, `callcenter_calls_live{status="active"} 2`} {
		if !strings.Contains(out, want) {
			t.Errorf("scrape is missing %q", want)
		}
	}
	if reads != 1 {
		t.Errorf("gauge source read %d times for two scrapes, want 1", reads)
	}
}
