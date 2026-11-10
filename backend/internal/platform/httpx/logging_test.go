package httpx

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"callcenter/internal/platform/reqctx"
)

func TestLoggingRecordsRouteAndAnnotationsButNoSecrets(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	mux := NewRouter()
	mux.HandleFunc("POST /v1/calls/{id}/hangup", func(w http.ResponseWriter, r *http.Request) {
		reqctx.Annotate(r.Context(), "tenant_id", "t-1", "user_id", "u-1")
		w.WriteHeader(http.StatusNoContent)
	})
	h := Chain(mux, Logging(logger))

	req := httptest.NewRequest("POST", "/v1/calls/9f2c/hangup?token=query-secret", strings.NewReader(`{"password":"body-secret"}`))
	req.Header.Set("Authorization", "Bearer bearer-secret")
	req.Header.Set("Cookie", "cc_session=cookie-secret")
	h.ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	for _, want := range []string{"route=\"POST /v1/calls/{id}/hangup\"", "tenant_id=t-1", "user_id=u-1", "status=204"} {
		if !strings.Contains(out, want) {
			t.Errorf("log line is missing %s: %s", want, out)
		}
	}
	for _, secret := range []string{"query-secret", "body-secret", "bearer-secret", "cookie-secret"} {
		if strings.Contains(out, secret) {
			t.Errorf("log line leaks %q: %s", secret, out)
		}
	}
}

func TestUnmatchedRequestsShareOneRouteLabel(t *testing.T) {
	var buf bytes.Buffer
	h := Chain(NewRouter(), Logging(slog.New(slog.NewTextHandler(&buf, nil))))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/random/"+strings.Repeat("a", 40), nil))
	if !strings.Contains(buf.String(), "route=unmatched") {
		t.Errorf("unmatched path should log route=unmatched: %s", buf.String())
	}
}
