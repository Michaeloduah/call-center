package maintenance

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"callcenter/internal/platform/database"
	"callcenter/internal/platform/dbtest"
)

func ownerConn(t *testing.T) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatalf("connect as owner: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func count(t *testing.T, conn *pgx.Conn, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

func TestRunDryRunReportsAndApplyDeletes(t *testing.T) {
	f := dbtest.New(t) // also migrates the test database
	tenantID := f.Tenant()
	userID := f.User(tenantID, "agent")
	f.InPlatform(func(q database.Querier) {
		old, fresh := time.Now().Add(-30*24*time.Hour), time.Now().Add(time.Hour)
		for i, exp := range []time.Time{old, fresh} {
			q.Exec(f.Ctx, `INSERT INTO sessions (user_id, token_hash, expires_at) VALUES ($1, $2, $3)`, userID, []byte(uuid.NewString()+string(rune('a'+i))), exp)
			q.Exec(f.Ctx, `INSERT INTO user_tokens (user_id, purpose, token_hash, expires_at) VALUES ($1, 'verify_email', $2, $3)`, userID, []byte(uuid.NewString()+string(rune('a'+i))), exp)
		}
	})

	conn := ownerConn(t)
	sessions := func() int { return count(t, conn, `SELECT count(*) FROM sessions WHERE user_id = $1`, userID) }

	dry, err := Run(context.Background(), conn, time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Sessions < 1 || dry.UserTokens < 1 {
		t.Errorf("dry run found nothing to clean: %+v", dry)
	}
	if got := sessions(); got != 2 {
		t.Fatalf("dry run changed data: %d sessions, want 2", got)
	}

	if _, err := Run(context.Background(), conn, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	if got := sessions(); got != 1 {
		t.Errorf("after apply %d sessions remain, want 1 (the unexpired one)", got)
	}
	if got := count(t, conn, `SELECT count(*) FROM user_tokens WHERE user_id = $1`, userID); got != 1 {
		t.Errorf("after apply %d tokens remain, want 1", got)
	}
}

func TestRunClearsOldWebhookPayloadsButKeepsTheEventId(t *testing.T) {
	dbtest.New(t)
	conn := ownerConn(t)
	eventID := "evt_" + uuid.NewString()
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO billing_webhook_events (provider, external_event_id, type, payload, created_at)
		VALUES ('fake', $1, 'payment.succeeded', '{"secret":"x"}', now() - interval '120 days')`, eventID); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), conn, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	var payload string
	if err := conn.QueryRow(context.Background(), `SELECT payload::text FROM billing_webhook_events WHERE external_event_id = $1`, eventID).Scan(&payload); err != nil {
		t.Fatalf("event row must remain for idempotency: %v", err)
	}
	if payload != "{}" {
		t.Errorf("payload = %s, want {}", payload)
	}
}
