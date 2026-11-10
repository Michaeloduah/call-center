package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"callcenter/internal/maintenance"
	"callcenter/internal/platform/config"
	"callcenter/internal/storage"
)

// connectOwner opens the owner-role connection operational jobs need (the runtime role cannot,
// and should not be able to, run these).
func connectOwner(ctx context.Context) (*pgx.Conn, error) {
	url := strings.TrimSpace(os.Getenv("MIGRATIONS_DATABASE_URL"))
	if url == "" {
		return nil, errors.New("MIGRATIONS_DATABASE_URL is required")
	}
	return pgx.Connect(ctx, url)
}

// runMaintenance removes expired credentials and old webhook payloads. It reports by default.
func runMaintenance(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("maintenance", flag.ContinueOnError)
	apply := fs.Bool("apply", false, "make the changes (default: report what would change)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	conn, err := connectOwner(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))

	report, err := maintenance.Run(ctx, conn, time.Now(), *apply)
	if err != nil {
		return err
	}
	verb := "would remove"
	if *apply {
		verb = "removed"
	}
	fmt.Printf("%s: %d expired sessions, %d used or expired tokens; %d webhook payloads cleared\n",
		verb, report.Sessions, report.UserTokens, report.WebhookPayloads)
	if !*apply {
		fmt.Println("dry run: nothing changed. Re-run with -apply to make these changes.")
	}
	return nil
}

// runStorageReconcile finds recordings whose tenant no longer exists. Deleting is explicit.
func runStorageReconcile(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("storage-reconcile", flag.ContinueOnError)
	del := fs.Bool("delete", false, "delete the orphaned objects (default: report only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	store, err := storage.NewAdmin(cfg.Storage)
	if err != nil {
		return err
	}
	conn, err := connectOwner(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))

	exists := func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
		rows, err := conn.Query(ctx, `SELECT id FROM tenants WHERE id = ANY($1)`, ids)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		found := map[uuid.UUID]bool{}
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			found[id] = true
		}
		return found, rows.Err()
	}
	result, err := maintenance.Reconcile(ctx, store, exists)
	if err != nil {
		return err
	}

	fmt.Printf("scanned %d objects; %d orphaned tenants; %d unrecognised keys\n", result.Scanned, len(result.Orphans), len(result.Unrecognised))
	for _, o := range result.Orphans {
		fmt.Printf("  tenant %s: %d objects, %d bytes\n", o.TenantID, o.Objects, o.Bytes)
	}
	for _, k := range result.Unrecognised {
		fmt.Printf("  unrecognised (never deleted): %s\n", k)
	}
	if !*del {
		if len(result.Orphans) > 0 {
			fmt.Println("report only: re-run with -delete to remove the orphaned objects.")
		}
		return nil
	}

	// Guard against pointing the job at the wrong database: with no tenants at all, every
	// object would look orphaned.
	var tenants int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM tenants`).Scan(&tenants); err != nil {
		return err
	}
	if tenants == 0 {
		return errors.New("refusing to delete: the tenants table is empty, so this is probably the wrong database")
	}
	n, err := maintenance.DeleteOrphans(ctx, store, result.Orphans)
	if err != nil {
		return err
	}
	fmt.Printf("deleted %d objects\n", n)
	return nil
}
