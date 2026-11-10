package httpx

import (
	"net/http"
	"strconv"

	"callcenter/internal/platform/apperr"
	"callcenter/internal/platform/reqctx"
)

// RejectObserver is told each time a named limiter rejects a request (metrics hook). It may be nil.
var RejectObserver func(limiter string)

// KeyFunc picks what a request is counted against (an IP, a user, a path value...). An empty key
// means "do not limit this request".
type KeyFunc func(r *http.Request) string

// ByIP counts requests per client IP (as established by ClientMeta).
func ByIP(r *http.Request) string {
	if ip := reqctx.MetaFrom(r.Context()).IP; ip.IsValid() {
		return ip.String()
	}
	return "unknown"
}

// ByUser counts requests per signed-in user and falls back to nothing for anonymous requests.
func ByUser(r *http.Request) string {
	if p, ok := reqctx.PrincipalFrom(r.Context()); ok {
		return p.UserID.String()
	}
	return ""
}

// ByPathValue counts requests per value of a path parameter (for example one call's id).
func ByPathValue(name string) KeyFunc {
	return func(r *http.Request) string { return r.PathValue(name) }
}

// Limit rejects requests over the limiter's budget with 429 and a Retry-After header. The name
// identifies the limiter in metrics.
func Limit(name string, l *RateLimiter, key KeyFunc) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if k := key(r); k != "" && !l.Allow(name+"|"+k) {
				if RejectObserver != nil {
					RejectObserver(name)
				}
				w.Header().Set("Retry-After", strconv.Itoa(int(l.Window().Seconds())))
				Error(w, r, apperr.TooManyRequests())
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
