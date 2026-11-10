package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// devValues are credentials that ship in the repository for local development. Running
// production with any of them would mean a publicly known secret protects real data.
var devValues = map[string]bool{
	"devkey": true,
	"devsecret-devsecret-devsecret-devsecret": true,
	"callcenter-dev-secret":                   true,
	"fake-billing-dev-secret":                 true,
	"callcenter":                              true,
	"callcenter_app":                          true,
}

// minLiveKitSecretLen is the shortest LiveKit API secret accepted in production.
const minLiveKitSecretLen = 32

// ValidateProduction refuses configurations that must never run in production. Every problem is
// reported at once so an operator can fix them in one pass. It is called by Load when APP_ENV is
// production; development is deliberately left permissive.
func (c Config) ValidateProduction() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	// Database: the runtime role must not be the schema owner, or row-level security would not bind it.
	app, appErr := url.Parse(c.DatabaseURL)
	if appErr != nil {
		bad("DATABASE_URL is not a valid URL")
	} else {
		if c.MigrationsDBURL != "" {
			if owner, err := url.Parse(c.MigrationsDBURL); err == nil && owner.User.Username() == app.User.Username() {
				bad("DATABASE_URL uses the same role as MIGRATIONS_DATABASE_URL; the runtime role must not own the tables")
			}
		}
		if pw, _ := app.User.Password(); devValues[pw] {
			bad("DATABASE_URL uses a development password")
		}
	}

	// Public addresses must be encrypted.
	if !strings.HasPrefix(c.WebBaseURL, "https://") {
		bad("WEB_BASE_URL must be an https URL")
	}
	if !strings.HasPrefix(c.LiveKit.PublicURL, "wss://") {
		bad("LIVEKIT_PUBLIC_URL must be a wss:// URL")
	}
	if !c.Storage.UseSSL {
		bad("STORAGE_USE_SSL must be true so playback links are https")
	}

	// Secrets.
	if devValues[c.LiveKit.APIKey] || devValues[c.LiveKit.APISecret] {
		bad("LIVEKIT_API_KEY / LIVEKIT_API_SECRET are development values")
	}
	if len(c.LiveKit.APISecret) < minLiveKitSecretLen {
		bad("LIVEKIT_API_SECRET must be at least %d characters", minLiveKitSecretLen)
	}
	if devValues[c.Storage.AccessKey] || devValues[c.Storage.SecretKey] {
		bad("STORAGE_ACCESS_KEY / STORAGE_SECRET_KEY are development values")
	}
	if c.Billing.Fake {
		bad("BILLING_FAKE must not be enabled in production")
	}

	// Mail must go somewhere real.
	switch strings.ToLower(c.SMTP.Host) {
	case "localhost", "127.0.0.1", "::1", "mailpit":
		bad("SMTP_HOST points at a local mail catcher")
	}

	// Client addresses come from X-Forwarded-For only when the peer is a proxy we named.
	if !c.TrustedProxiesSet {
		bad("TRUSTED_PROXIES must be set explicitly to the address range of your reverse proxy")
	} else if onlyLoopback(c.TrustedProxies) {
		bad("TRUSTED_PROXIES contains only loopback addresses; list your reverse proxy's range")
	}
	return errors.Join(errs...)
}

func onlyLoopback(prefixes []netip.Prefix) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, p := range prefixes {
		if !p.Addr().IsLoopback() {
			return false
		}
	}
	return true
}
