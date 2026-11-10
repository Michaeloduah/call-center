// Command cli runs operational tasks: schema migrations and bootstrapping the first platform admin.
//
//	cli migrate up|down|status
//	cli create-platform-admin -email admin@example.com -name "Jane Doe"
//	cli maintenance [-apply]          (dry run unless -apply)
//	cli storage-reconcile [-delete]   (report only unless -delete)
//	cli healthcheck <url>   (exit 0 when the URL answers 2xx; used by container health checks)
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"callcenter/internal/platform/database"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: cli <migrate|create-platform-admin|maintenance|storage-reconcile|healthcheck> [args]")
	}
	switch args[0] {
	case "migrate":
		return runMigrate(ctx, args[1:])
	case "create-platform-admin":
		return runCreatePlatformAdmin(ctx, args[1:])
	case "maintenance":
		return runMaintenance(ctx, args[1:])
	case "storage-reconcile":
		return runStorageReconcile(ctx, args[1:])
	case "healthcheck":
		return runHealthcheck(ctx, args[1:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runMigrate(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: cli migrate <up|down|status>")
	}
	url := strings.TrimSpace(os.Getenv("MIGRATIONS_DATABASE_URL"))
	if url == "" {
		return errors.New("MIGRATIONS_DATABASE_URL is required")
	}
	return database.Migrate(ctx, url, args[0])
}

// runHealthcheck lets a distroless image (no shell, no curl) check its own readiness.
func runHealthcheck(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: cli healthcheck <url>")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, args[0], nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("unhealthy: status %d", resp.StatusCode)
	}
	return nil
}
