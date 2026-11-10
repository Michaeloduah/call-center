package config

import (
	"net/netip"
	"strings"
	"testing"
)

func validProduction() Config {
	return Config{
		Env: "production", DatabaseURL: "postgres://app:s3cretAppPassw0rd@db.internal:5432/callcenter",
		MigrationsDBURL: "postgres://owner:0wnerPassw0rd@db.internal:5432/callcenter",
		WebBaseURL:      "https://app.example.com", SMTP: SMTPConfig{Host: "smtp.example.com"},
		LiveKit:           LiveKitConfig{PublicURL: "wss://media.example.com", APIKey: "APIprod1234", APISecret: strings.Repeat("s", 40)},
		Storage:           StorageConfig{UseSSL: true, AccessKey: "AKIAREAL", SecretKey: "real-secret-key"},
		TrustedProxies:    []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		TrustedProxiesSet: true,
	}
}

func TestValidProductionConfigPasses(t *testing.T) {
	if err := validProduction().ValidateProduction(); err != nil {
		t.Fatalf("valid production config rejected: %v", err)
	}
}

func TestProductionRefusesUnsafeConfig(t *testing.T) {
	tests := map[string]struct {
		mutate func(*Config)
		want   string
	}{
		"owner role at runtime": {func(c *Config) { c.DatabaseURL = "postgres://owner:xxxxxxxxxxxx@db/callcenter" }, "same role"},
		"dev database password": {func(c *Config) { c.DatabaseURL = "postgres://app:callcenter_app@db/callcenter" }, "development password"},
		"http web url":          {func(c *Config) { c.WebBaseURL = "http://app.example.com" }, "WEB_BASE_URL"},
		"ws livekit url":        {func(c *Config) { c.LiveKit.PublicURL = "ws://media.example.com" }, "LIVEKIT_PUBLIC_URL"},
		"plain storage":         {func(c *Config) { c.Storage.UseSSL = false }, "STORAGE_USE_SSL"},
		"dev livekit key":       {func(c *Config) { c.LiveKit.APIKey = "devkey" }, "development values"},
		"dev livekit secret":    {func(c *Config) { c.LiveKit.APISecret = "devsecret-devsecret-devsecret-devsecret" }, "development values"},
		"short livekit secret":  {func(c *Config) { c.LiveKit.APISecret = "short" }, "at least"},
		"dev storage secret":    {func(c *Config) { c.Storage.SecretKey = "callcenter-dev-secret" }, "STORAGE_"},
		"fake billing":          {func(c *Config) { c.Billing.Fake = true }, "BILLING_FAKE"},
		"local smtp":            {func(c *Config) { c.SMTP.Host = "localhost" }, "SMTP_HOST"},
		"proxies not set":       {func(c *Config) { c.TrustedProxiesSet = false }, "TRUSTED_PROXIES"},
		"loopback-only proxies": {func(c *Config) { c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")} }, "loopback"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			c := validProduction()
			tc.mutate(&c)
			err := c.ValidateProduction()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestProductionReportsEveryProblemAtOnce(t *testing.T) {
	c := validProduction()
	c.WebBaseURL, c.LiveKit.APIKey, c.Storage.UseSSL = "http://x", "devkey", false
	err := c.ValidateProduction()
	for _, want := range []string{"WEB_BASE_URL", "development values", "STORAGE_USE_SSL"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v should mention %q", err, want)
		}
	}
}
