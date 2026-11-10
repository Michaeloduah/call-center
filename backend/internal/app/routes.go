package app

import (
	"net/http"

	"callcenter/internal/audit"
	"callcenter/internal/auth"
	"callcenter/internal/billing"
	"callcenter/internal/board"
	"callcenter/internal/call"
	"callcenter/internal/callback"
	"callcenter/internal/chat"
	"callcenter/internal/department"
	"callcenter/internal/history"
	"callcenter/internal/media"
	"callcenter/internal/platform/httpx"
	"callcenter/internal/platform/reqctx"
	"callcenter/internal/presence"
	"callcenter/internal/recording"
	"callcenter/internal/routing"
	"callcenter/internal/settings"
	"callcenter/internal/tenant"
	"callcenter/internal/user"
	"callcenter/internal/widget"
)

// Handler builds the HTTP API. Authentication uses a bearer session token sent by the
// Next.js server; browsers never call this API with cookies, so CSRF does not apply here.
func (a *App) Handler() http.Handler {
	mux := httpx.NewRouter()

	authenticated := auth.Authenticate(a.Auth)
	guard := func(h http.HandlerFunc, roles ...reqctx.Role) http.Handler {
		return httpx.Chain(h, authenticated, httpx.Limit("user", a.Limits.User, httpx.ByUser), auth.RequireRole(roles...))
	}
	platformOnly := func(h http.HandlerFunc) http.Handler { return guard(h, reqctx.RolePlatformAdmin) }
	tenantAdmin := func(h http.HandlerFunc) http.Handler { return guard(h, reqctx.RoleTenantAdmin) }
	// Every tenant role can be an agent (membership in a department decides), so these only
	// require a tenant user; the services check the membership and scope.
	tenantUser := func(h http.HandlerFunc) http.Handler {
		return guard(h, reqctx.RoleTenantAdmin, reqctx.RoleSupervisor, reqctx.RoleAgent)
	}
	supervisor := func(h http.HandlerFunc) http.Handler { return guard(h, reqctx.RoleTenantAdmin, reqctx.RoleSupervisor) }
	anyUser := func(h http.HandlerFunc) http.Handler {
		return guard(h, reqctx.RolePlatformAdmin, reqctx.RoleTenantAdmin, reqctx.RoleSupervisor, reqctx.RoleAgent)
	}

	mux.HandleFunc("GET /healthz", a.Live)
	mux.HandleFunc("GET /readyz", a.Ready)

	// Auth
	ah := auth.NewHandler(a.Auth, a.AuthLimits)
	mux.HandleFunc("POST /v1/auth/login", ah.Login)
	mux.HandleFunc("POST /v1/auth/signup", ah.Signup)
	mux.HandleFunc("POST /v1/auth/verify-email", ah.VerifyEmail)
	mux.HandleFunc("POST /v1/auth/resend-verification", ah.ResendVerification)
	mux.HandleFunc("POST /v1/auth/forgot-password", ah.ForgotPassword)
	mux.HandleFunc("POST /v1/auth/reset-password", ah.ResetPassword)
	mux.HandleFunc("POST /v1/auth/invites/lookup", ah.LookupInvite)
	mux.HandleFunc("POST /v1/auth/invites/accept", ah.AcceptInvite)
	mux.Handle("GET /v1/auth/me", anyUser(ah.Me))
	mux.Handle("POST /v1/auth/logout", anyUser(ah.Logout))

	// Platform admin
	th := tenant.NewHandler(a.Tenants)
	mux.Handle("GET /v1/platform/tenants", platformOnly(th.List))
	mux.Handle("POST /v1/platform/tenants", platformOnly(th.Create))
	mux.Handle("GET /v1/platform/tenants/{id}", platformOnly(th.Get))
	mux.Handle("PUT /v1/platform/tenants/{id}", platformOnly(th.Update))
	mux.Handle("DELETE /v1/platform/tenants/{id}", platformOnly(th.Delete))
	mux.Handle("POST /v1/platform/tenants/{id}/suspend", platformOnly(th.Suspend))
	mux.Handle("POST /v1/platform/tenants/{id}/activate", platformOnly(th.Activate))

	sh := settings.NewHandler(a.Settings)
	mux.Handle("GET /v1/platform/settings", platformOnly(sh.GetPlatform))
	mux.Handle("PUT /v1/platform/settings", platformOnly(sh.UpdatePlatform))
	mux.Handle("GET /v1/platform/audit-logs", platformOnly(audit.NewHandler(a.AuditQuery).List))

	// Tenant admin
	uh := user.NewHandler(a.Users)
	mux.Handle("GET /v1/admin/users", tenantAdmin(uh.List))
	mux.Handle("POST /v1/admin/users", tenantAdmin(uh.Create))
	mux.Handle("GET /v1/admin/users/{id}", tenantAdmin(uh.Get))
	mux.Handle("PUT /v1/admin/users/{id}", tenantAdmin(uh.Update))
	mux.Handle("DELETE /v1/admin/users/{id}", tenantAdmin(uh.Delete))
	mux.Handle("POST /v1/admin/users/{id}/disable", tenantAdmin(uh.Disable))
	mux.Handle("POST /v1/admin/users/{id}/enable", tenantAdmin(uh.Enable))
	mux.Handle("POST /v1/admin/users/{id}/resend-invite", tenantAdmin(uh.ResendInvite))

	dh := department.NewHandler(a.Departments)
	mux.Handle("GET /v1/admin/departments", tenantAdmin(dh.List))
	mux.Handle("POST /v1/admin/departments", tenantAdmin(dh.Create))
	mux.Handle("GET /v1/admin/departments/{id}", tenantAdmin(dh.Get))
	mux.Handle("PUT /v1/admin/departments/{id}", tenantAdmin(dh.Update))
	mux.Handle("DELETE /v1/admin/departments/{id}", tenantAdmin(dh.Delete))
	mux.Handle("PUT /v1/admin/departments/{id}/members", tenantAdmin(dh.SetMembers))
	mux.Handle("PUT /v1/admin/departments/{id}/supervisors", tenantAdmin(dh.SetSupervisors))
	mux.Handle("PUT /v1/admin/departments/{id}/business-hours", tenantAdmin(dh.SetBusinessHours))

	wh := widget.NewHandler(a.Widgets)
	mux.Handle("GET /v1/admin/widgets", tenantAdmin(wh.List))
	mux.Handle("POST /v1/admin/widgets", tenantAdmin(wh.Create))
	mux.Handle("GET /v1/admin/widgets/{id}", tenantAdmin(wh.Get))
	mux.Handle("PUT /v1/admin/widgets/{id}", tenantAdmin(wh.Update))
	mux.Handle("DELETE /v1/admin/widgets/{id}", tenantAdmin(wh.Delete))

	// Public caller endpoints (no user session; calls are authorised by their caller token).
	ch := call.NewHandler(a.Calls, media.Listeners{a.Calls, a.Recordings}, a.Media, a.CallLimits, a.Logger)
	mux.Handle("GET /v1/public/widgets/{key}", httpx.Chain(http.HandlerFunc(wh.Public), httpx.Limit("widget_config", a.Limits.Widget, httpx.ByIP)))
	mux.HandleFunc("POST /v1/public/widgets/{key}/calls", ch.Create)
	mux.Handle("GET /v1/public/calls/{id}", httpx.Chain(http.HandlerFunc(ch.Status), httpx.Limit("call_status", a.Limits.Status, httpx.ByPathValue("id"))))
	mux.HandleFunc("POST /v1/public/calls/{id}/hangup", ch.HangUp)
	webhookLimit := httpx.Limit("webhook", a.Limits.Webhook, httpx.ByIP)
	mux.Handle("POST /v1/webhooks/livekit", httpx.Chain(http.HandlerFunc(ch.MediaWebhook), webhookLimit))

	// Agent console
	ph := presence.NewHandler(a.Presence)
	rh := routing.NewHandler(a.Routing, a.Hub)
	mux.Handle("GET /v1/agent/session", tenantUser(rh.Session))
	mux.Handle("GET /v1/agent/events", tenantUser(rh.Events))
	mux.Handle("PUT /v1/agent/presence", tenantUser(ph.SetStatus))
	mux.Handle("POST /v1/agent/presence/heartbeat", tenantUser(ph.Heartbeat))
	mux.Handle("POST /v1/agent/offers/{id}/accept", tenantUser(rh.Accept))
	mux.Handle("POST /v1/agent/offers/{id}/decline", tenantUser(rh.Decline))
	mux.Handle("GET /v1/agent/calls/{id}/media", tenantUser(rh.Media))
	mux.Handle("POST /v1/agent/calls/{id}/end", tenantUser(ch.AgentEnd))

	// Billing
	billh := billing.NewHandler(a.Billing)
	mux.Handle("GET /v1/platform/plans", platformOnly(billh.ListPlans))
	mux.Handle("POST /v1/platform/plans", platformOnly(billh.CreatePlan))
	mux.Handle("GET /v1/platform/plans/{id}", platformOnly(billh.GetPlan))
	mux.Handle("PUT /v1/platform/plans/{id}", platformOnly(billh.UpdatePlan))
	mux.Handle("DELETE /v1/platform/plans/{id}", platformOnly(billh.DeletePlan))
	mux.Handle("POST /v1/platform/plans/{id}/prices", platformOnly(billh.CreatePrice))
	mux.Handle("PUT /v1/platform/prices/{id}", platformOnly(billh.UpdatePrice))
	mux.Handle("DELETE /v1/platform/prices/{id}", platformOnly(billh.DeletePrice))
	mux.Handle("POST /v1/platform/prices/{id}/sync", platformOnly(billh.SyncPrice))
	mux.Handle("GET /v1/platform/tenants/{id}/billing", platformOnly(billh.PlatformTenantBilling))
	mux.Handle("GET /v1/plans", tenantUser(billh.Plans))
	mux.Handle("GET /v1/admin/billing", tenantAdmin(billh.Overview))
	mux.Handle("PUT /v1/admin/billing/policies", tenantAdmin(billh.SetPolicies))
	mux.Handle("POST /v1/admin/billing/checkout", tenantAdmin(billh.Checkout))
	mux.Handle("POST /v1/admin/billing/cancel", tenantAdmin(billh.Cancel))
	mux.Handle("POST /v1/webhooks/paystack", httpx.Chain(billh.Webhook(billing.ProviderPaystack), webhookLimit))
	mux.Handle("POST /v1/webhooks/stripe", httpx.Chain(billh.Webhook(billing.ProviderStripe), webhookLimit))
	if a.FakeBilling != nil { // development only: simulated provider events
		mux.Handle("POST /v1/webhooks/fake", httpx.Chain(billh.Webhook(billing.ProviderFake), webhookLimit))
	}

	// Chat
	chh := chat.NewHandler(a.Chat)
	mux.HandleFunc("POST /v1/public/calls/{id}/messages", chh.CallerSend)
	mux.HandleFunc("GET /v1/public/calls/{id}/messages", chh.CallerList)
	mux.Handle("POST /v1/agent/calls/{id}/messages", tenantUser(chh.AgentSend))
	mux.Handle("GET /v1/agent/calls/{id}/messages", tenantUser(chh.AgentList))

	// Callbacks
	cbh := callback.NewHandler(a.Callbacks, a.CallbackLimits)
	mux.HandleFunc("POST /v1/public/widgets/{key}/callbacks", cbh.CreateForWidget)
	mux.HandleFunc("POST /v1/public/calls/{id}/callback", cbh.CreateForCall)
	mux.Handle("GET /v1/callbacks", tenantUser(cbh.List))
	mux.Handle("GET /v1/callbacks/{id}", tenantUser(cbh.Get))
	mux.Handle("POST /v1/callbacks/{id}/claim", tenantUser(cbh.Claim))
	mux.Handle("POST /v1/callbacks/{id}/release", tenantUser(cbh.Release))
	mux.Handle("POST /v1/callbacks/{id}/complete", tenantUser(cbh.Complete))
	mux.Handle("POST /v1/callbacks/{id}/cancel", tenantUser(cbh.Cancel))
	mux.Handle("POST /v1/admin/callbacks/{id}/assign", tenantAdmin(cbh.Assign))

	// Call history
	hh := history.NewHandler(a.History)
	mux.Handle("GET /v1/calls", tenantUser(hh.List))
	mux.Handle("GET /v1/calls/{id}", tenantUser(hh.Get))

	// Recordings
	rech := recording.NewHandler(a.Recordings)
	mux.Handle("POST /v1/calls/{id}/recording/access", httpx.Chain(supervisor(rech.Access), httpx.Limit("recording_access", a.Limits.Recording, httpx.ByUser)))
	mux.Handle("DELETE /v1/calls/{id}/recording", tenantAdmin(rech.Delete))
	mux.Handle("GET /v1/platform/recordings/deleted", platformOnly(rech.ListDeleted))
	mux.Handle("POST /v1/platform/recordings/{id}/access", platformOnly(rech.PlatformAccess))
	mux.Handle("POST /v1/platform/recordings/{id}/restore", platformOnly(rech.Restore))

	// Supervisor live board
	bh := board.NewHandler(a.Board, a.Hub)
	mux.Handle("GET /v1/live/board", supervisor(bh.Board))
	mux.Handle("GET /v1/live/events", supervisor(bh.Events))

	mux.Handle("GET /v1/admin/settings", tenantAdmin(sh.GetTenant))
	mux.Handle("PUT /v1/admin/settings", tenantAdmin(sh.UpdateTenant))

	return httpx.Chain(mux,
		httpx.Recover,
		httpx.Logging(a.Logger),
		httpx.SecurityHeaders,
		httpx.ClientMeta(a.Config.TrustedProxies),
		httpx.Limit("global", a.Limits.Global, httpx.ByIP),
	)
}
