package http

import (
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/service"
)

// tokenBucket is a per-key rate limiter. It is in-process on purpose: it
// protects a single instance from bursts cheaply, and Redis carries the
// cluster-wide quotas that need to be shared. Buckets are swept so the map
// cannot grow without bound under attack.
type tokenBucket struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64 // tokens per second
	burst   float64
	lastGC  time.Time
	nowFn   func() time.Time
	maxKeys int
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newTokenBucket(perMinute int, burst int) *tokenBucket {
	return &tokenBucket{
		buckets: make(map[string]*bucket),
		rate:    float64(perMinute) / 60.0,
		burst:   float64(burst),
		nowFn:   time.Now,
		lastGC:  time.Now(),
		maxKeys: 50_000,
	}
}

func (t *tokenBucket) allow(key string) bool {
	now := t.nowFn()
	t.mu.Lock()
	defer t.mu.Unlock()

	if now.Sub(t.lastGC) > time.Minute {
		t.gcLocked(now)
	}
	b, ok := t.buckets[key]
	if !ok {
		if len(t.buckets) >= t.maxKeys {
			// Table is saturated; shed rather than allocate unboundedly.
			return false
		}
		b = &bucket{tokens: t.burst, last: now}
		t.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * t.rate
	if b.tokens > t.burst {
		b.tokens = t.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (t *tokenBucket) gcLocked(now time.Time) {
	for k, b := range t.buckets {
		// A bucket idle long enough to have fully refilled carries no state.
		if now.Sub(b.last) > 10*time.Minute {
			delete(t.buckets, k)
		}
	}
	t.lastGC = now
}

// rateLimit keys on the authenticated user when present, falling back to the
// client IP for anonymous endpoints such as login.
func rateLimit(tb *tokenBucket, log logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := clientIP(r)
			if u := service.UserFromContext(r.Context()); u != nil {
				key = "user:" + u.ID.String()
			}
			if !tb.allow(key) {
				w.Header().Set("Retry-After", "60")
				writeError(w, r, log, &domain.Error{
					Kind:    domain.KindRateLimited,
					Code:    "rate_limited",
					Message: "Too many requests. Please slow down and try again shortly.",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// clientIP trusts no proxy header by default: X-Forwarded-For is attacker
// controlled unless a known proxy terminates the connection, and a spoofable
// key makes the limiter useless.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
