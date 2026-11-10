// Command api runs the CallCenter HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // department timezones must validate even on hosts without zoneinfo

	"callcenter/internal/app"
	"callcenter/internal/platform/config"
	"callcenter/internal/platform/database"
)

const rateLimitSweepInterval = 5 * time.Minute

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	logger := newLogger(cfg)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := database.Connect(ctx, cfg.DatabaseURL, database.WithMaxConns(int32(cfg.DBMaxConns)))
	if err != nil {
		return err
	}
	defer db.Close()

	a, err := app.New(cfg, db, logger)
	if err != nil {
		return err
	}
	a.RunBackground(ctx)
	go sweepRateLimiters(ctx, a)
	if cfg.MetricsAddr != "" {
		go func() {
			if err := a.ServeMetrics(ctx, cfg.MetricsAddr); err != nil {
				logger.Error("metrics listener", "error", err)
			}
		}()
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           a.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("api listening", "addr", cfg.HTTPAddr, "env", cfg.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	// Event streams end first (browsers reconnect elsewhere), then in-flight requests finish,
	// then background tasks such as starting a recording are awaited.
	a.Hub.Close()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	if err := a.Shutdown(shutdownCtx); err != nil {
		logger.Warn("background tasks still running at shutdown", "error", err)
	}
	return nil
}

func newLogger(cfg config.Config) *slog.Logger {
	if cfg.IsProduction() {
		return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func sweepRateLimiters(ctx context.Context, a *app.App) {
	t := time.NewTicker(rateLimitSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, l := range append(append(a.AuthLimits.All(), a.CallLimits, a.ChatLimits, a.CallbackLimits), a.Limits.All()...) {
				l.Sweep()
			}
		}
	}
}
