package call_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"callcenter/internal/call"
	"callcenter/internal/media"
	"callcenter/internal/platform/apperr"
	"callcenter/internal/platform/database"
	"callcenter/internal/platform/dbtest"
	"callcenter/internal/widget"
)

type noopMedia struct{}

func (noopMedia) CreateRoom(context.Context, string) error { return nil }
func (noopMedia) DeleteRoom(context.Context, string) error { return nil }
func (noopMedia) StartRecording(context.Context, string, media.RecordingTarget) (string, error) {
	return "", nil
}
func (noopMedia) SendData(context.Context, string, string, []byte) error { return nil }
func (noopMedia) JoinToken(string, media.Participant) (string, error)    { return "t", nil }
func (noopMedia) PublicURL() string                                      { return "ws://x" }
func (noopMedia) ParseWebhook(*http.Request) (media.Event, error)        { return media.Event{}, nil }

type noopRouter struct{}

func (noopRouter) CallEnded(context.Context, call.EndedCall) error { return nil }
func (noopRouter) Trigger(uuid.UUID)                               {}

type openPlan struct{}

func (openPlan) CallsBlocked(context.Context, uuid.UUID) (bool, error) { return false, nil }

type noUsage struct{}

func (noUsage) CheckUsage(uuid.UUID) {}

// site sets up a tenant with a department open all week, an available agent and a widget.
func site(f *dbtest.Fixture) (publicKey string) {
	tenant := f.Tenant()
	dept := f.Department(tenant, "Support")
	for day := range 7 {
		f.Exec(`INSERT INTO department_business_hours (department_id, tenant_id, weekday, opens_at, closes_at) VALUES ($1, $2, $3, '00:00', '23:59')`, dept, tenant, day)
	}
	agent := f.Agent(tenant, dept)
	f.Available(tenant, agent, time.Hour)
	publicKey = "wk_" + uuid.NewString()[:8] + uuid.NewString()[:8] + uuid.NewString()[:6]
	f.Exec(`INSERT INTO widgets (tenant_id, department_id, name, public_key, allowed_origins) VALUES ($1, $2, 'W', $3, ARRAY['https://site.test'])`, tenant, dept, publicKey)
	return publicKey
}

func newService(f *dbtest.Fixture, caps call.Caps) *call.Service {
	return call.NewService(f.DB, call.NewRepository(), widget.NewRepository(), noopMedia{}, noopRouter{}, openPlan{}, noUsage{}, caps,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func wantBusy(t *testing.T, err error) {
	t.Helper()
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Code != "busy" {
		t.Fatalf("error = %v, want code busy", err)
	}
}

func TestLiveCallCapsAreEnforcedPerTenantAndInTotal(t *testing.T) {
	f := dbtest.New(t)
	keyA, keyB := site(f), site(f)
	create := func(svc *call.Service, key string) error {
		_, err := svc.Create(f.Ctx, key, call.CreateInput{Name: "Ada", Consent: true})
		return err
	}

	perTenant := newService(f, call.Caps{PerTenant: 2})
	for i := range 2 {
		if err := create(perTenant, keyA); err != nil {
			t.Fatalf("call %d below the per-tenant cap: %v", i+1, err)
		}
	}
	wantBusy(t, create(perTenant, keyA))
	if err := create(perTenant, keyB); err != nil {
		t.Fatalf("another tenant was refused by this tenant's cap: %v", err)
	}

	// The total cap counts every tenant's live calls. Other tests share this database, so the test
	// relies only on calls it created itself: some now exist, so a total of 1 refuses everyone...
	wantBusy(t, create(newService(f, call.Caps{PerTenant: 50, Total: 1}), keyA))
	wantBusy(t, create(newService(f, call.Caps{PerTenant: 50, Total: 1}), keyB))
	// ...and a very large total admits a call again.
	if err := create(newService(f, call.Caps{PerTenant: 50, Total: 1_000_000}), keyB); err != nil {
		t.Fatalf("call under a large total cap: %v", err)
	}
}

type downMedia struct{ noopMedia }

func (downMedia) CreateRoom(context.Context, string) error { return errors.New("livekit unreachable") }

func TestMediaOutageAnswersUnavailableAndLeavesNoQueuedCall(t *testing.T) {
	f := dbtest.New(t)
	key := site(f)
	svc := call.NewService(f.DB, call.NewRepository(), widget.NewRepository(), downMedia{}, noopRouter{}, openPlan{}, noUsage{},
		call.Caps{PerTenant: 50}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	_, err := svc.Create(f.Ctx, key, call.CreateInput{Name: "Ada", Consent: true})

	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Kind != apperr.KindUnavailable || appErr.Code != "media_unavailable" {
		t.Fatalf("error = %v, want a media_unavailable application error", err)
	}
	var queued int
	f.InPlatform(func(q database.Querier) {
		if err := q.QueryRow(f.Ctx, `SELECT count(*) FROM calls c JOIN widgets w ON w.id = c.widget_id WHERE w.public_key = $1 AND c.status = 'queued'`, key).Scan(&queued); err != nil {
			t.Fatal(err)
		}
	})
	if queued != 0 {
		t.Errorf("%d call(s) left queued although no one can join them", queued)
	}
}
