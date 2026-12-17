package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestSecurityHeaders(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Test without HTTPS requirement (default for tests)
	wrapped := SecurityHeaders(SecurityHeadersConfig{})(handler)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rr := httptest.NewRecorder()

	wrapped.ServeHTTP(rr, req)

	expectedHeaders := map[string]string{
		"X-Content-Type-Options":     "nosniff",
		"X-Frame-Options":            "DENY",
		"Referrer-Policy":            "strict-origin-when-cross-origin",
		"Cross-Origin-Opener-Policy": "same-origin",
	}

	for header, expected := range expectedHeaders {
		if got := rr.Header().Get(header); got != expected {
			t.Errorf("expected %s header to be %q, got %q", header, expected, got)
		}
	}

	// Verify CSP
	csp := rr.Header().Get("Content-Security-Policy")
	if csp == "" {
		t.Error("expected Content-Security-Policy header to be set")
	}
	cspChecks := []string{
		"default-src 'self'",
		"frame-ancestors 'none'",
		"base-uri 'self'",
		"form-action 'self'",
	}
	for _, check := range cspChecks {
		if !strings.Contains(csp, check) {
			t.Errorf("expected CSP to contain %q", check)
		}
	}
	if strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP must not contain 'unsafe-inline', got: %s", csp)
	}

	// Verify Permissions-Policy
	pp := rr.Header().Get("Permissions-Policy")
	if pp == "" {
		t.Error("expected Permissions-Policy header to be set")
	}
	if !strings.Contains(pp, "geolocation=()") {
		t.Error("expected Permissions-Policy to disable geolocation")
	}
}

func TestSecurityHeaders_HTTPSEnforcement(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	t.Run("redirects HTTP to HTTPS when RequireHTTPS is true", func(t *testing.T) {
		wrapped := SecurityHeaders(SecurityHeadersConfig{RequireHTTPS: true})(handler)

		req := httptest.NewRequest(http.MethodGet, "http://example.com/test", nil)
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		if rr.Code != http.StatusMovedPermanently {
			t.Errorf("expected redirect status %d, got %d",
				http.StatusMovedPermanently, rr.Code)
		}

		location := rr.Header().Get("Location")
		if location != "https://example.com/test" {
			t.Errorf("expected redirect to https://example.com/test, got %s", location)
		}
	})

	t.Run("allows HTTPS requests and sets HSTS when RequireHTTPS is true", func(t *testing.T) {
		wrapped := SecurityHeaders(SecurityHeadersConfig{RequireHTTPS: true})(handler)

		req := httptest.NewRequest(http.MethodGet, "https://example.com/test", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Errorf("expected status %d, got %d", http.StatusOK, rr.Code)
		}

		hsts := rr.Header().Get("Strict-Transport-Security")
		if hsts == "" {
			t.Error("expected HSTS header to be set")
		}
		if !strings.Contains(hsts, "max-age=31536000") {
			t.Errorf("expected HSTS max-age of 1 year, got %s", hsts)
		}
		if !strings.Contains(hsts, "includeSubDomains") {
			t.Errorf("expected HSTS to include subdomains, got %s", hsts)
		}
	})

	t.Run("does not set HSTS when RequireHTTPS is false", func(t *testing.T) {
		wrapped := SecurityHeaders(SecurityHeadersConfig{RequireHTTPS: false})(handler)

		req := httptest.NewRequest(http.MethodGet, "http://example.com/test", nil)
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Errorf("expected status %d, got %d", http.StatusOK, rr.Code)
		}

		hsts := rr.Header().Get("Strict-Transport-Security")
		if hsts != "" {
			t.Errorf("expected no HSTS header when RequireHTTPS is false, got %s", hsts)
		}
	})

	t.Run("does not redirect when RequireHTTPS is false", func(t *testing.T) {
		wrapped := SecurityHeaders(SecurityHeadersConfig{RequireHTTPS: false})(handler)

		req := httptest.NewRequest(http.MethodGet, "http://example.com/test", nil)
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Errorf("expected status %d, got %d", http.StatusOK, rr.Code)
		}
	})

	t.Run("redirect uses CanonicalHost not attacker-controlled Host header", func(t *testing.T) {
		wrapped := SecurityHeaders(SecurityHeadersConfig{
			RequireHTTPS:  true,
			CanonicalHost: "secretapi.example.com",
		})(handler)

		req := httptest.NewRequest(http.MethodGet, "/secret-path", nil)
		req.Host = "evil.com"
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		if rr.Code != http.StatusMovedPermanently {
			t.Errorf("expected redirect status %d, got %d",
				http.StatusMovedPermanently, rr.Code)
		}
		location := rr.Header().Get("Location")
		if location != "https://secretapi.example.com/secret-path" {
			t.Errorf("expected redirect to canonical host, got %q", location)
		}
		if strings.Contains(location, "evil.com") {
			t.Errorf("redirect must not use attacker-controlled Host header, got %q", location)
		}
	})

	t.Run("redirect falls back to Host header when CanonicalHost is empty", func(t *testing.T) {
		wrapped := SecurityHeaders(SecurityHeadersConfig{RequireHTTPS: true})(handler)

		req := httptest.NewRequest(http.MethodGet, "/path", nil)
		req.Host = "myapp.example.com"
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		location := rr.Header().Get("Location")
		if location != "https://myapp.example.com/path" {
			t.Errorf("expected fallback redirect to r.Host, got %q", location)
		}
	})
}

func TestRateLimiter(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	t.Run("passes through when redis is nil", func(t *testing.T) {
		rl := NewRateLimiter(nil, DefaultRateLimitConfig())
		wrapped := rl.Handler(handler)

		for i := range 100 {
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			req.RemoteAddr = "192.168.1.1:12345"
			rr := httptest.NewRecorder()
			wrapped.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Errorf("request %d: expected %d, got %d",
					i+1, http.StatusOK, rr.Code)
			}
		}
	})

	t.Run("default config has sensible values", func(t *testing.T) {
		cfg := DefaultRateLimitConfig()
		if cfg.PostLimit <= 0 {
			t.Errorf("expected positive PostLimit, got %d", cfg.PostLimit)
		}
		if cfg.GetLimit <= 0 {
			t.Errorf("expected positive GetLimit, got %d", cfg.GetLimit)
		}
		if cfg.Window <= 0 {
			t.Errorf("expected positive Window, got %v", cfg.Window)
		}
	})
}

func TestRateLimiter_ClientSubject(t *testing.T) {
	trusted := RateLimitConfig{TrustedProxyCIDR: "10.0.0.0/8"}
	cases := []struct {
		name       string
		cfg        RateLimitConfig
		remoteAddr string
		realIP     string
		forwarded  []string
		want       string
	}{
		{"untrusted peer ignores headers", trusted, "1.2.3.4:9999", "9.9.9.9", []string{"8.8.8.8"}, "1.2.3.4"},
		{"no trusted proxy ignores headers", RateLimitConfig{}, "10.0.0.1:1", "9.9.9.9", nil, "10.0.0.1"},
		{"trusted peer uses X-Real-IP", trusted, "10.0.0.1:1", "9.9.9.9", []string{"8.8.8.8"}, "9.9.9.9"},
		{"invalid X-Real-IP is ignored", trusted, "10.0.0.1:1", "not-an-ip", nil, "10.0.0.1"},
		{"rightmost forwarded entry wins", trusted, "10.0.0.1:1", "", []string{"6.6.6.6, 5.5.5.5"}, "5.5.5.5"},
		{"trusted hops are skipped", trusted, "10.0.0.1:1", "", []string{"6.6.6.6, 5.5.5.5, 10.0.0.2"}, "5.5.5.5"},
		{"spoofed garbage on the left is ignored", trusted, "10.0.0.1:1", "", []string{"garbage, 5.5.5.5"}, "5.5.5.5"},
		{"malformed rightmost entry stops the walk", trusted, "10.0.0.1:1", "", []string{"5.5.5.5, garbage"}, "10.0.0.1"},
		{"all trusted hops use the leftmost", trusted, "10.0.0.1:1", "", []string{"10.0.0.3, 10.0.0.2"}, "10.0.0.3"},
		{"repeated headers are read in order", trusted, "10.0.0.1:1", "", []string{"6.6.6.6", "5.5.5.5"}, "5.5.5.5"},
		{"IPv6 is grouped by /64", RateLimitConfig{}, "[2001:db8:1:2:3:4:5:6]:443", "", nil, "2001:db8:1:2::/64"},
		{"IPv4-mapped IPv6 is unmapped", RateLimitConfig{}, "[::ffff:1.2.3.4]:80", "", nil, "1.2.3.4"},
		{"unparseable peer is used as is", RateLimitConfig{}, "@", "", nil, "@"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			req.RemoteAddr = c.remoteAddr
			if c.realIP != "" {
				req.Header.Set("X-Real-IP", c.realIP)
			}
			for _, v := range c.forwarded {
				req.Header.Add("X-Forwarded-For", v)
			}
			if got := NewRateLimiter(nil, c.cfg).clientSubject(req); got != c.want {
				t.Errorf("clientSubject() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestRateLimiter_SpoofedForwardedForDoesNotBypassLimit(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	rl := NewRateLimiter(rdb, RateLimitConfig{
		PostLimit: 2, GetLimit: 2, Window: time.Minute, TrustedProxyCIDR: "10.0.0.0/8",
	})
	wrapped := rl.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// The proxy appends the real client to whatever the client sent, as
	// nginx's $proxy_add_x_forwarded_for does, so only the left part varies.
	var codes []int
	for i := range 3 {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.RemoteAddr = "10.0.0.1:1"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d, 198.51.100.7", i))
		rr := httptest.NewRecorder()
		wrapped.ServeHTTP(rr, req)
		codes = append(codes, rr.Code)
	}
	if codes[2] != http.StatusTooManyRequests {
		t.Fatalf("rotating the spoofed entry escaped the limit, got %v", codes)
	}
}

func TestContentLengthValidator(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	t.Run("allows GET requests without Content-Length", func(t *testing.T) {
		wrapped := ContentLengthValidator(1024)(handler)

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Errorf("expected status %d, got %d", http.StatusOK, rr.Code)
		}
	})

	t.Run("rejects POST without Content-Length", func(t *testing.T) {
		wrapped := ContentLengthValidator(1024)(handler)

		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.ContentLength = -1
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		if rr.Code != http.StatusLengthRequired {
			t.Errorf("expected status %d, got %d", http.StatusLengthRequired, rr.Code)
		}
	})

	t.Run("rejects POST with Content-Length exceeding max", func(t *testing.T) {
		wrapped := ContentLengthValidator(1024)(handler)

		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.ContentLength = 2048
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("expected status %d, got %d",
				http.StatusRequestEntityTooLarge, rr.Code)
		}
	})

	t.Run("allows POST with valid Content-Length", func(t *testing.T) {
		wrapped := ContentLengthValidator(1024)(handler)

		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("test"))
		req.ContentLength = 4
		rr := httptest.NewRecorder()

		wrapped.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Errorf("expected status %d, got %d", http.StatusOK, rr.Code)
		}
	})
}

func TestRateLimiter_Limits(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	rl := NewRateLimiter(rdb, RateLimitConfig{PostLimit: 2, GetLimit: 3, Window: time.Minute})
	wrapped := rl.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	do := func(method, addr string) int {
		req := httptest.NewRequest(method, "/", nil)
		req.RemoteAddr = addr
		rr := httptest.NewRecorder()
		wrapped.ServeHTTP(rr, req)
		return rr.Code
	}

	for i := range 2 {
		if code := do(http.MethodPost, "1.1.1.1:1"); code != http.StatusOK {
			t.Fatalf("POST %d: got %d", i+1, code)
		}
	}
	if code := do(http.MethodPost, "1.1.1.1:1"); code != http.StatusTooManyRequests {
		t.Fatalf("POST over limit: got %d", code)
	}
	// GET has its own counter, and other clients are unaffected.
	if code := do(http.MethodGet, "1.1.1.1:1"); code != http.StatusOK {
		t.Fatalf("GET after POST limit: got %d", code)
	}
	if code := do(http.MethodPost, "2.2.2.2:1"); code != http.StatusOK {
		t.Fatalf("POST from other IP: got %d", code)
	}

	// The window is fixed from the first hit, so it resets after Window.
	mr.FastForward(time.Minute)
	if code := do(http.MethodPost, "1.1.1.1:1"); code != http.StatusOK {
		t.Fatalf("POST after window reset: got %d", code)
	}
}
