// Package maintenance holds the housekeeping jobs run from the CLI: removing rows that can no
// longer be used, and finding recordings left behind by deleted tenants.
package maintenance

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// credentialGrace keeps expired sessions and tokens briefly for incident investigation.
	credentialGrace = 7 * 24 * time.Hour
	// WebhookPayloadRetention is how long a billing webhook keeps its raw payload. The event id
	// stays forever: it is what makes redelivered webhooks harmless.
	WebhookPayloadRetention = 90 * 24 * time.Hour
)

// Report counts what a run removed (or, in a dry run, would remove).
type Report struct {
	Sessions        int64
	UserTokens      int64
	WebhookPayloads int64
}

// Beginner is the part of a connection or pool the job needs.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Run executes every job in one transaction. Without apply the transaction is rolled back, so a
// dry run reports exactly what an apply would do. It needs a role that may delete from
// sessions and user_tokens and update billing_webhook_events (the owner role).
func Run(ctx context.Context, db Beginner, now time.Time, apply bool) (Report, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("begin maintenance: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var r Report
	grace := now.Add(-credentialGrace)
	steps := []struct {
		name string
		sql  string
		args []any
		into *int64
	}{
		{"sessions", `DELETE FROM sessions WHERE expires_at < $1 OR revoked_at < $1`, []any{grace}, &r.Sessions},
		{"user tokens", `DELETE FROM user_tokens WHERE expires_at < $1 OR used_at < $1`, []any{grace}, &r.UserTokens},
		{"webhook payloads", `UPDATE billing_webhook_events SET payload = '{}'::jsonb WHERE created_at < $1 AND payload <> '{}'::jsonb`,
			[]any{now.Add(-WebhookPayloadRetention)}, &r.WebhookPayloads},
	}
	for _, s := range steps {
		tag, err := tx.Exec(ctx, s.sql, s.args...)
		if err != nil {
			return Report{}, fmt.Errorf("clean %s: %w", s.name, err)
		}
		*s.into = tag.RowsAffected()
	}
	if !apply {
		return r, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return Report{}, fmt.Errorf("commit maintenance: %w", err)
	}
	return r, nil
}
