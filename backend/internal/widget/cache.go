package widget

import (
	"sync"
	"time"
)

// configCacheTTL is how long a public widget config is reused. The page is fetched on every load
// of a customer's website (and again by the web app's proxy), and building it runs several
// queries, so a few seconds of caching removes most of that load. Availability (agents online,
// opening hours) may therefore lag by this long.
const configCacheTTL = 5 * time.Second

// maxCachedConfigs bounds memory: a crawler asking for random keys cannot grow the cache.
const maxCachedConfigs = 1000

type cachedConfig struct {
	cfg     *PublicConfig
	expires time.Time
}

type configCache struct {
	mu      sync.Mutex
	entries map[string]cachedConfig
	now     func() time.Time
}

func newConfigCache() *configCache {
	return &configCache{entries: map[string]cachedConfig{}, now: time.Now}
}

func (c *configCache) get(key string) (*PublicConfig, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || c.now().After(e.expires) {
		return nil, false
	}
	copied := *e.cfg
	return &copied, true
}

func (c *configCache) put(key string, cfg *PublicConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxCachedConfigs {
		for k, e := range c.entries { // drop expired entries first; if still full, start over
			if c.now().After(e.expires) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxCachedConfigs {
			c.entries = map[string]cachedConfig{}
		}
	}
	copied := *cfg
	c.entries[key] = cachedConfig{cfg: &copied, expires: c.now().Add(configCacheTTL)}
}
