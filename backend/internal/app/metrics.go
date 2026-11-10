package app

import (
	"context"
	"errors"
	"net/http"
	"time"

	"callcenter/internal/platform/httpx"
	"callcenter/internal/platform/metrics"
)

// ServeMetrics registers the metric sources that need the running app and serves /metrics on
// addr until ctx ends. It is meant to be called once, on an internal address: metrics describe
// load and tenants' traffic shape and must not be reachable from the internet.
func (a *App) ServeMetrics(ctx context.Context, addr string) error {
	metrics.RegisterPool(a.DB)
	metrics.RegisterCallGauges(a.Calls.LiveByStatus)
	httpx.RejectObserver = func(limiter string) { metrics.RateLimited.WithLabelValues(limiter).Inc() }

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", metrics.Handler())
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	a.Logger.Info("metrics listening", "addr", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
