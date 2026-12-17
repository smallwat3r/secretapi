package app

import (
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/smallwat3r/secretapi/internal/utility"

	"github.com/redis/go-redis/v9"
)

// ContentLengthValidator validates Content-Length header for requests with bodies.
// It rejects requests without Content-Length or with excessive Content-Length.
func ContentLengthValidator(maxSize int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Only validate methods that typically have request bodies
			if r.Method == http.MethodPost || r.Method == http.MethodPut ||
				r.Method == http.MethodPatch {
				// Check if Content-Length header is present
				// r.ContentLength is -1 if not specified or chunked encoding
				if r.ContentLength < 0 {
					utility.HttpError(w, http.StatusLengthRequired,
						"Content-Length header is required")
					return
				}
				// Reject if Content-Length exceeds maximum
				if r.ContentLength > maxSize {
					utility.HttpError(w, http.StatusRequestEntityTooLarge,
						"Content-Length exceeds maximum allowed size")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// NoStore stops browsers and proxies from keeping API responses, which can
// carry a passcode or a decrypted secret.
func NoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// SecurityHeadersConfig holds configuration for security headers middleware.
type SecurityHeadersConfig struct {
	RequireHTTPS  bool
	CanonicalHost string // used for HTTPS redirects; falls back to r.Host if empty
}

// isHTTPS reports whether the request arrived over HTTPS, either directly or
// via a TLS-terminating proxy. X-Forwarded-Proto is deliberately trusted
// without a CIDR check: spoofing it only changes scheme detection for the
// sender's own request, unlike the IP-identity headers used for rate
// limiting, which are gated behind TrustedProxyCIDR.
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// SecurityHeaders adds security-related HTTP headers to responses.
func SecurityHeaders(cfg SecurityHeadersConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// HTTPS enforcement with HSTS
			// Skip redirect for /health endpoint to allow internal health checks
			if cfg.RequireHTTPS && r.URL.Path != "/health" {
				if !isHTTPS(r) {
					// Use configured canonical host to prevent open redirect via
					// attacker-controlled Host header.
					host := cfg.CanonicalHost
					if host == "" {
						host = r.Host
					}
					target := "https://" + host + r.URL.RequestURI()
					http.Redirect(w, r, target, http.StatusMovedPermanently)
					return
				}
				// HSTS: instruct browsers to only use HTTPS for 1 year
				w.Header().Set("Strict-Transport-Security",
					"max-age=31536000; includeSubDomains")
			}

			// Prevent MIME type sniffing
			w.Header().Set("X-Content-Type-Options", "nosniff")
			// Prevent clickjacking (also enforced by CSP frame-ancestors)
			w.Header().Set("X-Frame-Options", "DENY")
			// Control referrer information
			w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
			// Content Security Policy
			csp := "default-src 'self'; script-src 'self'; " +
				"style-src 'self'; " +
				"img-src 'self' data:; font-src 'self'; connect-src 'self'; " +
				"frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
			w.Header().Set("Content-Security-Policy", csp)
			// Restrict browser features
			w.Header().Set("Permissions-Policy",
				"geolocation=(), microphone=(), camera=(), payment=(), usb=()")
			// Isolate browsing context
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")

			next.ServeHTTP(w, r)
		})
	}
}

// RateLimitConfig holds configuration for rate limiting.
type RateLimitConfig struct {
	PostLimit        int           // max POST requests per window
	GetLimit         int           // max GET requests per window
	Window           time.Duration // time window for rate limiting
	TrustedProxyCIDR string        // CIDR from which X-Real-IP/X-Forwarded-For are trusted
}

// DefaultRateLimitConfig returns sensible default rate limits.
func DefaultRateLimitConfig() RateLimitConfig {
	return RateLimitConfig{
		PostLimit: 30,  // 30 POST requests per minute
		GetLimit:  120, // 120 GET requests per minute
		Window:    time.Minute,
	}
}

// parseAddr parses an address with or without a port, as found in
// RemoteAddr or a proxy header. IPv4-mapped IPv6 addresses are unmapped so
// they match IPv4 ranges and share a rate limit bucket with their IPv4 form.
func parseAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap().WithZone(""), true
	}
	return netip.Addr{}, false
}

// rateLimitSubject groups IPv6 clients by /64, the block a single host or
// site is usually given, so rotating addresses within it does not reset the
// limit.
func rateLimitSubject(addr netip.Addr) string {
	if addr.Is6() {
		if prefix, err := addr.Prefix(64); err == nil {
			return prefix.String()
		}
	}
	return addr.String()
}

// RateLimiterMiddleware uses Redis for distributed rate limiting.
type RateLimiterMiddleware struct {
	rdb          *redis.Client
	postLimit    int
	getLimit     int
	window       time.Duration
	trustedProxy netip.Prefix // invalid (zero) when no proxy is trusted
}

// NewRateLimiter creates a new Redis-based rate limiter middleware.
func NewRateLimiter(rdb *redis.Client, cfg RateLimitConfig) *RateLimiterMiddleware {
	m := &RateLimiterMiddleware{
		rdb:       rdb,
		postLimit: cfg.PostLimit,
		getLimit:  cfg.GetLimit,
		window:    cfg.Window,
	}
	if cfg.TrustedProxyCIDR != "" {
		prefix, err := netip.ParsePrefix(cfg.TrustedProxyCIDR)
		if err != nil {
			log.Printf("ignoring invalid trusted proxy CIDR %q: %v", cfg.TrustedProxyCIDR, err)
		} else {
			m.trustedProxy = prefix.Masked()
		}
	}
	return m
}

// clientSubject returns what a request is counted against. Proxy headers are
// only read when the connection comes from the trusted proxy, which must
// overwrite X-Real-IP. Without it, the rightmost X-Forwarded-For entry outside
// the trusted range is used, as entries further left can come from the
// client. Header values that are not IP addresses are ignored.
func (m *RateLimiterMiddleware) clientSubject(r *http.Request) string {
	remote, ok := parseAddr(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr
	}
	if !m.trustedProxy.IsValid() || !m.trustedProxy.Contains(remote) {
		return rateLimitSubject(remote)
	}

	if realIP, ok := parseAddr(r.Header.Get("X-Real-IP")); ok {
		return rateLimitSubject(realIP)
	}

	client := remote
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := parseAddr(hops[i])
		if !ok {
			break // nothing left of a malformed entry can be trusted
		}
		client = hop
		if !m.trustedProxy.Contains(hop) {
			break
		}
	}
	return rateLimitSubject(client)
}

// Handler returns the HTTP middleware handler.
func (m *RateLimiterMiddleware) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip rate limiting if Redis is not configured (e.g., in tests)
		if m.rdb == nil {
			next.ServeHTTP(w, r)
			return
		}

		var limit int
		switch r.Method {
		case http.MethodPost:
			limit = m.postLimit
		case http.MethodGet:
			limit = m.getLimit
		default:
			next.ServeHTTP(w, r)
			return
		}

		key := fmt.Sprintf("ratelimit:%s:%s", m.clientSubject(r), r.Method)

		// Use a pipeline to atomically increment and set expiry.
		// This avoids a race condition where the process could crash between
		// INCR and EXPIRE, leaving a key without TTL. ExpireNX only sets the
		// TTL when the key has none, so the window is fixed from the first
		// request rather than sliding forward on every hit.
		pipe := m.rdb.TxPipeline()
		incr := pipe.Incr(r.Context(), key)
		pipe.ExpireNX(r.Context(), key, m.window)
		_, err := pipe.Exec(r.Context())
		if err != nil {
			log.Printf("rate limit redis error: %v", err)
			next.ServeHTTP(w, r)
			return
		}

		if int(incr.Val()) > limit {
			utility.HttpError(w, http.StatusTooManyRequests, "rate limit exceeded")
			return
		}

		next.ServeHTTP(w, r)
	})
}
