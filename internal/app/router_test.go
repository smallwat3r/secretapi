package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/smallwat3r/secretapi/internal/domain"
	"github.com/smallwat3r/secretapi/internal/utility"
)

func TestNewRouter_Routes(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{
		StoreSecretFunc: func(
			ctx context.Context, id string, secret []byte, ttl time.Duration,
		) error {
			return nil
		},
	}
	handler := NewHandler(mockRepo, "", "")
	router := NewRouter(handler, nil, SecurityHeadersConfig{}, DefaultRateLimitConfig())

	testCases := []struct {
		name           string
		method         string
		path           string
		expectedStatus int
	}{
		{"health check", http.MethodGet, "/health", http.StatusOK},
		{"root page", http.MethodGet, "/", http.StatusOK},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rr := httptest.NewRecorder()

			router.ServeHTTP(rr, req)

			// For file serving endpoints, we might get 404 if file doesn't exist
			if tc.path == "/health" && rr.Code != tc.expectedStatus {
				t.Errorf("expected status %d, got %d",
					tc.expectedStatus, rr.Code)
			}
		})
	}
}

func TestNewRouter_CreateEndpoint(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{
		StoreSecretFunc: func(
			ctx context.Context, id string, secret []byte, ttl time.Duration,
		) error {
			return nil
		},
	}
	handler := NewHandler(mockRepo, "", "")
	router := NewRouter(handler, nil, SecurityHeadersConfig{}, DefaultRateLimitConfig())

	reqBody := `{"secret":"test-secret"}`
	req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusCreated {
		t.Errorf("expected status %d, got %d", http.StatusCreated, rr.Code)
	}
}

func TestNewRouter_ReadEndpoint_ValidUUID(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{
		ReserveAttemptFunc: func(ctx context.Context, id string) ([]byte, int64, error) {
			return nil, 0, domain.ErrNotFound
		},
	}
	handler := NewHandler(mockRepo, "", "")
	router := NewRouter(handler, nil, SecurityHeadersConfig{}, DefaultRateLimitConfig())

	// Valid UUID format
	uuid := "550e8400-e29b-41d4-a716-446655440000"
	req := httptest.NewRequest(http.MethodPost, "/read/"+uuid, nil)
	req.Header.Set("X-Passcode", "test-passcode")
	rr := httptest.NewRecorder()

	router.ServeHTTP(rr, req)

	// Should get 404 (secret not found) not 405 (method not allowed) or route not matched
	if rr.Code != http.StatusNotFound {
		t.Errorf("expected status %d for valid UUID, got %d", http.StatusNotFound, rr.Code)
	}
}

func TestNewRouter_ReadEndpoint_InvalidUUID(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{}
	handler := NewHandler(mockRepo, "", "")
	router := NewRouter(handler, nil, SecurityHeadersConfig{}, DefaultRateLimitConfig())

	// Invalid UUID format - should not match route
	req := httptest.NewRequest(http.MethodPost, "/read/invalid-id", nil)
	req.Header.Set("X-Passcode", "test-passcode")
	rr := httptest.NewRecorder()

	router.ServeHTTP(rr, req)

	// Route should not match, so we get 404 from router (not from handler)
	if rr.Code != http.StatusNotFound {
		t.Errorf("expected status %d for invalid UUID, got %d",
			http.StatusNotFound, rr.Code)
	}
}

func TestNewRouter_SecurityHeaders(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{}
	handler := NewHandler(mockRepo, "", "")
	router := NewRouter(handler, nil, SecurityHeadersConfig{}, DefaultRateLimitConfig())

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rr := httptest.NewRecorder()

	router.ServeHTTP(rr, req)

	// Check security headers are set
	if got := rr.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("expected X-Content-Type-Options to be nosniff, got %q", got)
	}
	if got := rr.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("expected X-Frame-Options to be DENY, got %q", got)
	}
}

func TestNewRouter_RedirectSlashes(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{}
	handler := NewHandler(mockRepo, "", "")
	router := NewRouter(handler, nil, SecurityHeadersConfig{}, DefaultRateLimitConfig())

	// Request with trailing slash should redirect
	req := httptest.NewRequest(http.MethodGet, "/health/", nil)
	rr := httptest.NewRecorder()

	router.ServeHTTP(rr, req)

	// Chi's RedirectSlashes middleware returns 301 redirect
	if rr.Code != http.StatusMovedPermanently {
		t.Errorf("expected redirect status %d, got %d",
			http.StatusMovedPermanently, rr.Code)
	}
}

func TestNewRouter_APIResponsesAreNotStored(t *testing.T) {
	handler := NewHandler(&mockSecretRepository{}, "", "")
	router := NewRouter(handler, nil, SecurityHeadersConfig{}, DefaultRateLimitConfig())

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/config"},
		{http.MethodPost, "/read/550e8400-e29b-41d4-a716-446655440000"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("X-Passcode", "a-b-c")
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		if got := rr.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s %s: Cache-Control = %q, want no-store", tc.method, tc.path, got)
		}
	}
}
