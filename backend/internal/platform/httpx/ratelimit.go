package httpx

import (
	"sync"
	"time"
)

// RateLimiter is a fixed-window counter keyed by an arbitrary string (IP, email, ...).
//
// It is in-memory, so limits are per API instance: with N instances the effective limit is N times
// the configured one. The reference deployment puts a reverse proxy in front, which should also
// rate-limit at the edge (docs/OPERATIONS.md); sharing state between instances would put a query or
// a new dependency on every request.
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	buckets map[string]*bucket
	now     func() time.Time
}

type bucket struct {
	count   int
	resetAt time.Time
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{limit: limit, window: window, buckets: make(map[string]*bucket), now: time.Now}
}

// Allow records one attempt for key and reports whether it is within the limit.
func (l *RateLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok || now.After(b.resetAt) {
		l.buckets[key] = &bucket{count: 1, resetAt: now.Add(l.window)}
		return true
	}
	b.count++
	return b.count <= l.limit
}

// Sweep removes expired buckets; call it periodically to bound memory.
func (l *RateLimiter) Sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for k, b := range l.buckets {
		if now.After(b.resetAt) {
			delete(l.buckets, k)
		}
	}
}

// Window is how long one counting window lasts.
func (l *RateLimiter) Window() time.Duration { return l.window }
