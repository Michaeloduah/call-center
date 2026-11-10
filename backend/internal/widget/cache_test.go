package widget

import (
	"testing"
	"time"
)

func TestConfigCacheExpiresAndHandsOutCopies(t *testing.T) {
	now := time.Now()
	c := newConfigCache()
	c.now = func() time.Time { return now }

	if _, ok := c.get("wk_a"); ok {
		t.Fatal("empty cache returned a hit")
	}
	c.put("wk_a", &PublicConfig{PublicKey: "wk_a", Availability: AvailabilityOpen})
	got, ok := c.get("wk_a")
	if !ok || got.Availability != AvailabilityOpen {
		t.Fatalf("get after put = %+v, %v", got, ok)
	}
	got.Availability = AvailabilityClosed // a caller changing its copy must not change the cache
	if again, _ := c.get("wk_a"); again.Availability != AvailabilityOpen {
		t.Fatal("the cache hands out shared state")
	}

	now = now.Add(configCacheTTL + time.Millisecond)
	if _, ok := c.get("wk_a"); ok {
		t.Fatal("entry survived past its TTL")
	}
}

func TestConfigCacheStaysBounded(t *testing.T) {
	c := newConfigCache()
	for i := range maxCachedConfigs * 3 { // a crawler asking for endless distinct keys
		c.put("wk_"+string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676)), &PublicConfig{})
	}
	if len(c.entries) > maxCachedConfigs {
		t.Fatalf("cache grew to %d entries, want at most %d", len(c.entries), maxCachedConfigs)
	}
}
