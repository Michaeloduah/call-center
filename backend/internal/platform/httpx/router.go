package httpx

import (
	"net/http"

	"callcenter/internal/platform/reqctx"
)

// Router is a ServeMux that records the matched pattern on the request's annotations. The
// logging and metrics middleware sit outside the mux and cannot read r.Pattern themselves
// (inner middleware replace the request), so the pattern is passed through the context.
type Router struct{ *http.ServeMux }

func NewRouter() *Router { return &Router{http.NewServeMux()} }

func (r *Router) Handle(pattern string, h http.Handler) {
	r.ServeMux.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		reqctx.SetRoute(req.Context(), pattern)
		h.ServeHTTP(w, req)
	}))
}

func (r *Router) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	r.Handle(pattern, http.HandlerFunc(h))
}
