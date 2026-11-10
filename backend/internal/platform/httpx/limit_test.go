package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"callcenter/internal/platform/reqctx"
)

func TestLimitRejectsOverTheBudgetWithRetryAfter(t *testing.T) {
	var rejected []string
	RejectObserver = func(name string) { rejected = append(rejected, name) }
	defer func() { RejectObserver = nil }()

	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
		Limit("test", NewRateLimiter(2, time.Minute), ByPathValue("id")))

	do := func(id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for i := range 2 {
		if w := do("a"); w.Code != http.StatusNoContent {
			t.Fatalf("request %d: status %d, want 204", i+1, w.Code)
		}
	}
	w := do("a")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "60" {
		t.Fatalf("over the limit: status %d retry-after %q", w.Code, w.Header().Get("Retry-After"))
	}
	if do("b").Code != http.StatusNoContent {
		t.Fatal("another key was limited too")
	}
	if len(rejected) != 1 || rejected[0] != "test" {
		t.Fatalf("observer saw %v, want one rejection of 'test'", rejected)
	}
}

func TestEmptyKeySkipsTheLimiter(t *testing.T) {
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
		Limit("t", NewRateLimiter(1, time.Minute), ByUser))
	for range 5 { // anonymous: no user key, never limited by this limiter
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != http.StatusNoContent {
			t.Fatalf("anonymous request limited: %d", w.Code)
		}
	}
	user := uuid.New()
	do := func() int {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r = r.WithContext(reqctx.WithPrincipal(r.Context(), reqctx.Principal{UserID: user}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if do() != http.StatusNoContent || do() != http.StatusTooManyRequests {
		t.Fatal("a signed-in user is limited per user id")
	}
}
