package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smallwat3r/secretapi/internal/domain"
	"github.com/smallwat3r/secretapi/internal/utility"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"
)

type mockSecretRepository struct {
	StoreSecretFunc func(ctx context.Context, id string, secret []byte,
		ttl time.Duration) error
	ReserveAttemptFunc func(ctx context.Context, id string) ([]byte, int64, error)
	DeleteSecretFunc   func(ctx context.Context, id string) (bool, error)
	PingFunc           func(ctx context.Context) error
}

func (m *mockSecretRepository) StoreSecret(
	ctx context.Context, id string, secret []byte, ttl time.Duration,
) error {
	if m.StoreSecretFunc != nil {
		return m.StoreSecretFunc(ctx, id, secret, ttl)
	}
	return nil
}

func (m *mockSecretRepository) ReserveAttempt(
	ctx context.Context, id string,
) ([]byte, int64, error) {
	if m.ReserveAttemptFunc != nil {
		return m.ReserveAttemptFunc(ctx, id)
	}
	return nil, 0, domain.ErrNotFound
}

func (m *mockSecretRepository) DeleteSecret(ctx context.Context, id string) (bool, error) {
	if m.DeleteSecretFunc != nil {
		return m.DeleteSecretFunc(ctx, id)
	}
	return true, nil
}

func (m *mockSecretRepository) Ping(ctx context.Context) error {
	if m.PingFunc != nil {
		return m.PingFunc(ctx)
	}
	return nil
}

func TestHandler_HandleHealth(t *testing.T) {
	t.Run("returns ok without redis check", func(t *testing.T) {
		handler := NewHandler(nil, "", "")
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rr := httptest.NewRecorder()

		handler.HandleHealth(rr, req)

		if status := rr.Code; status != http.StatusOK {
			t.Errorf("wrong status code: got %v want %v", status, http.StatusOK)
		}
		if body := rr.Body.String(); body != "ok" {
			t.Errorf("handler returned unexpected body: got %v want %v", body, "ok")
		}
	})

	t.Run("returns ok when redis check passes", func(t *testing.T) {
		mockRepo := &mockSecretRepository{
			PingFunc: func(ctx context.Context) error {
				return nil
			},
		}
		handler := NewHandler(mockRepo, "", "")
		req := httptest.NewRequest(http.MethodGet, "/health?redis=true", nil)
		rr := httptest.NewRecorder()

		handler.HandleHealth(rr, req)

		if status := rr.Code; status != http.StatusOK {
			t.Errorf("wrong status code: got %v want %v", status, http.StatusOK)
		}
		if body := rr.Body.String(); body != "ok" {
			t.Errorf("handler returned unexpected body: got %v want %v", body, "ok")
		}
	})

	t.Run("returns service unavailable when redis check fails", func(t *testing.T) {
		mockRepo := &mockSecretRepository{
			PingFunc: func(ctx context.Context) error {
				return errors.New("connection refused")
			},
		}
		handler := NewHandler(mockRepo, "", "")
		req := httptest.NewRequest(http.MethodGet, "/health?redis=true", nil)
		rr := httptest.NewRecorder()

		handler.HandleHealth(rr, req)

		if status := rr.Code; status != http.StatusServiceUnavailable {
			t.Errorf("wrong status code: got %v want %v",
				status, http.StatusServiceUnavailable)
		}
		if body := rr.Body.String(); body != "redis unavailable" {
			t.Errorf("handler returned unexpected body: got %v want %v",
				body, "redis unavailable")
		}
	})
}

func TestHandler_HandleConfig(t *testing.T) {
	handler := NewHandler(nil, "", "")
	req := httptest.NewRequest(http.MethodGet, "/config", nil)
	rr := httptest.NewRecorder()

	handler.HandleConfig(rr, req)

	if status := rr.Code; status != http.StatusOK {
		t.Errorf("wrong status code: got %v want %v", status, http.StatusOK)
	}

	var res domain.ConfigRes
	if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
		t.Fatalf("could not decode response: %v", err)
	}

	if res.MaxSecretSize != domain.MaxSecretSize {
		t.Errorf("wrong max_secret_size: got %v want %v",
			res.MaxSecretSize, domain.MaxSecretSize)
	}
	if len(res.ExpiryOptions) == 0 {
		t.Error("expected expiry_options to be non-empty")
	}
}

func TestHandler_HandleConfig_DefaultTheme(t *testing.T) {
	testCases := []struct {
		defaultTheme string
		wantTheme    string
	}{
		{"", ""},
		{"light", "light"},
		{"dark", "dark"},
	}

	for _, tc := range testCases {
		t.Run("default_theme="+tc.defaultTheme, func(t *testing.T) {
			handler := NewHandler(nil, tc.defaultTheme, "")
			req := httptest.NewRequest(http.MethodGet, "/config", nil)
			rr := httptest.NewRecorder()

			handler.HandleConfig(rr, req)

			if status := rr.Code; status != http.StatusOK {
				t.Fatalf("wrong status code: got %v want %v", status, http.StatusOK)
			}
			var res domain.ConfigRes
			if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
				t.Fatalf("could not decode response: %v", err)
			}
			if res.DefaultTheme != tc.wantTheme {
				t.Errorf("wrong default_theme: got %q want %q", res.DefaultTheme, tc.wantTheme)
			}
		})
	}
}

func TestHandler_HandleCreate(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{}
	handler := NewHandler(mockRepo, "", "")

	t.Run("successful creation", func(t *testing.T) {
		mockRepo.StoreSecretFunc = func(
			ctx context.Context, id string, secret []byte, ttl time.Duration,
		) error {
			return nil
		}
		reqBody := `{"secret":"my-secret","expiry":"1h"}`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		rr := httptest.NewRecorder()

		handler.HandleCreate(rr, req)

		if status := rr.Code; status != http.StatusCreated {
			t.Errorf("wrong status code: got %v want %v", status, http.StatusCreated)
		}
		var res domain.CreateRes
		if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
			t.Fatalf("could not decode response: %v", err)
		}
		if res.ID == "" {
			t.Error("expected non-empty ID in response")
		}
		if res.Passcode == "" {
			t.Error("expected non-empty passcode in response")
		}
		if res.ReadURL == "" {
			t.Error("expected non-empty URL in response")
		}
		if !strings.Contains(res.ReadURL, res.ID) {
			t.Error("expected URL to contain the secret ID")
		}
	})

	t.Run("successful creation with default expiry", func(t *testing.T) {
		var capturedTTL time.Duration
		mockRepo.StoreSecretFunc = func(
			ctx context.Context, id string, secret []byte, ttl time.Duration,
		) error {
			capturedTTL = ttl
			return nil
		}
		reqBody := `{"secret":"my-secret"}`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		rr := httptest.NewRecorder()

		handler.HandleCreate(rr, req)

		if status := rr.Code; status != http.StatusCreated {
			t.Errorf("wrong status code: got %v want %v", status, http.StatusCreated)
		}
		if capturedTTL != 24*time.Hour {
			t.Errorf("expected ttl to be 24h, got %v", capturedTTL)
		}
	})

	t.Run("bad request - invalid json", func(t *testing.T) {
		reqBody := `{"secret":`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		rr := httptest.NewRecorder()
		handler.HandleCreate(rr, req)
		if status := rr.Code; status != http.StatusBadRequest {
			t.Errorf("wrong status: got %v want %v", status, http.StatusBadRequest)
		}
	})

	t.Run("bad request - missing secret", func(t *testing.T) {
		reqBody := `{}`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		rr := httptest.NewRecorder()
		handler.HandleCreate(rr, req)
		if status := rr.Code; status != http.StatusBadRequest {
			t.Errorf("wrong status: got %v want %v", status, http.StatusBadRequest)
		}
	})

	t.Run("bad request - invalid expiry", func(t *testing.T) {
		reqBody := `{"secret":"my-secret","expiry":"1y"}`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		rr := httptest.NewRecorder()
		handler.HandleCreate(rr, req)
		if status := rr.Code; status != http.StatusBadRequest {
			t.Errorf("wrong status: got %v want %v", status, http.StatusBadRequest)
		}
	})

	t.Run("bad request - secret too large", func(t *testing.T) {
		largeSecret := strings.Repeat("a", 64*1024+1)
		reqBody := `{"secret":"` + largeSecret + `"}`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		rr := httptest.NewRecorder()
		handler.HandleCreate(rr, req)
		if status := rr.Code; status != http.StatusRequestEntityTooLarge {
			t.Errorf("handler returned wrong status code: got %v want %v",
				status, http.StatusRequestEntityTooLarge)
		}
	})

	t.Run("internal server error - store secret fails", func(t *testing.T) {
		mockRepo.StoreSecretFunc = func(
			ctx context.Context, id string, secret []byte, ttl time.Duration,
		) error {
			return errors.New("db error")
		}
		reqBody := `{"secret":"my-secret","expiry":"1h"}`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		rr := httptest.NewRecorder()
		handler.HandleCreate(rr, req)
		if status := rr.Code; status != http.StatusInternalServerError {
			t.Errorf("handler returned wrong status code: got %v want %v",
				status, http.StatusInternalServerError)
		}
	})
}

func TestHandler_HandleRead(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{}
	handler := NewHandler(mockRepo, "", "")
	secretID := "test-id"
	passcode, err := utility.GeneratePasscode()
	if err != nil {
		t.Fatalf("failed to generate passcode: %v", err)
	}
	secretText := "my-secret"
	encryptedSecret, _ := utility.Encrypt(context.Background(), []byte(secretText), passcode)

	// reserveFirst hands out the stored secret as the first attempt.
	reserveFirst := func(ctx context.Context, id string) ([]byte, int64, error) {
		if id == secretID {
			return encryptedSecret, 1, nil
		}
		return nil, 0, domain.ErrNotFound
	}

	t.Run("successful read", func(t *testing.T) {
		mockRepo.ReserveAttemptFunc = reserveFirst
		mockRepo.DeleteSecretFunc = func(ctx context.Context, id string) (bool, error) {
			return true, nil
		}

		req := httptest.NewRequest(http.MethodPost, "/read/"+secretID, nil)
		req.Header.Set("X-Passcode", passcode)

		// add chi URL param context
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", secretID)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)

		if status := rr.Code; status != http.StatusOK {
			t.Errorf("wrong status code: got %v want %v", status, http.StatusOK)
		}
		var res domain.ReadRes
		if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
			t.Fatalf("could not decode response: %v", err)
		}
		if res.Secret != secretText {
			t.Errorf("wrong secret: got %v want %v", res.Secret, secretText)
		}
	})

	t.Run("successful read in plain format", func(t *testing.T) {
		mockRepo.ReserveAttemptFunc = reserveFirst
		mockRepo.DeleteSecretFunc = func(ctx context.Context, id string) (bool, error) {
			return true, nil
		}

		target := &url.URL{
			Path:     "/read/" + secretID,
			RawQuery: "format=plain",
		}
		req := httptest.NewRequest(http.MethodPost, target.String(), nil)
		req.Header.Set("X-Passcode", passcode)

		// add chi URL param context
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", secretID)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)

		if status := rr.Code; status != http.StatusOK {
			t.Errorf("wrong status code: got %v want %v", status, http.StatusOK)
		}
		if body := rr.Body.String(); body != secretText {
			t.Errorf("handler returned wrong secret: got %v want %v", body, secretText)
		}
		if contentType := rr.Header().Get("Content-Type"); contentType != "text/plain" {
			t.Errorf("wrong content type: got %v want %v",
				contentType, "text/plain")
		}
	})

	t.Run("not found", func(t *testing.T) {
		mockRepo.ReserveAttemptFunc = reserveFirst
		req := httptest.NewRequest(http.MethodPost, "/read/wrong-id", nil)
		req.Header.Set("X-Passcode", passcode)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", "wrong-id")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)
		if status := rr.Code; status != http.StatusNotFound {
			t.Errorf("wrong status: got %v want %v",
				status, http.StatusNotFound)
		}
	})

	t.Run("unauthorized - wrong passcode", func(t *testing.T) {
		mockRepo.ReserveAttemptFunc = reserveFirst
		deleteCalled := false
		mockRepo.DeleteSecretFunc = func(ctx context.Context, id string) (bool, error) {
			deleteCalled = true
			return true, nil
		}
		t.Cleanup(func() { mockRepo.DeleteSecretFunc = nil })
		req := httptest.NewRequest(http.MethodPost, "/read/"+secretID, nil)
		req.Header.Set("X-Passcode", "wrong-pass")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", secretID)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)
		if status := rr.Code; status != http.StatusUnauthorized {
			t.Errorf("wrong status: got %v want %v", status, http.StatusUnauthorized)
		}

		var res domain.ReadRes
		if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
			t.Fatalf("could not decode response: %v", err)
		}
		if res.RemainingAttempts == nil {
			t.Fatal("expected remaining_attempts in response")
		}
		if *res.RemainingAttempts != 2 {
			t.Errorf("expected 2 remaining attempts, got %d", *res.RemainingAttempts)
		}
		if deleteCalled {
			t.Error("secret must not be deleted before the last attempt")
		}
	})

	t.Run("unauthorized - last attempt deletes the secret", func(t *testing.T) {
		mockRepo.ReserveAttemptFunc = func(ctx context.Context, id string) ([]byte, int64, error) {
			return encryptedSecret, domain.MaxReadAttempts, nil
		}
		var deletedID string
		mockRepo.DeleteSecretFunc = func(ctx context.Context, id string) (bool, error) {
			deletedID = id
			return true, nil
		}
		t.Cleanup(func() { mockRepo.DeleteSecretFunc = nil })
		req := httptest.NewRequest(http.MethodPost, "/read/"+secretID, nil)
		req.Header.Set("X-Passcode", "wrong-pass")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", secretID)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)
		if status := rr.Code; status != http.StatusUnauthorized {
			t.Errorf("wrong status: got %v want %v", status, http.StatusUnauthorized)
		}
		var res domain.ReadRes
		if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
			t.Fatalf("could not decode response: %v", err)
		}
		if res.RemainingAttempts == nil || *res.RemainingAttempts != 0 {
			t.Errorf("expected 0 remaining attempts, got %v", res.RemainingAttempts)
		}
		if deletedID != secretID {
			t.Errorf("expected secret %q to be deleted, got %q", secretID, deletedID)
		}
	})

	t.Run("too many attempts in progress", func(t *testing.T) {
		mockRepo.ReserveAttemptFunc = func(ctx context.Context, id string) ([]byte, int64, error) {
			return nil, domain.MaxReadAttempts, domain.ErrTooManyAttempts
		}
		req := httptest.NewRequest(http.MethodPost, "/read/"+secretID, nil)
		req.Header.Set("X-Passcode", passcode)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", secretID)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)
		if status := rr.Code; status != http.StatusTooManyRequests {
			t.Errorf("wrong status: got %v want %v", status, http.StatusTooManyRequests)
		}
		if strings.Contains(rr.Body.String(), secretText) {
			t.Error("secret must not be returned when no attempt was reserved")
		}
	})

	t.Run("not found - lost the delete race", func(t *testing.T) {
		mockRepo.ReserveAttemptFunc = reserveFirst
		mockRepo.DeleteSecretFunc = func(ctx context.Context, id string) (bool, error) {
			return false, nil
		}
		req := httptest.NewRequest(http.MethodPost, "/read/"+secretID, nil)
		req.Header.Set("X-Passcode", passcode)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", secretID)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)
		if status := rr.Code; status != http.StatusNotFound {
			t.Errorf("wrong status: got %v want %v", status, http.StatusNotFound)
		}
		if strings.Contains(rr.Body.String(), secretText) {
			t.Error("secret must not be returned when another reader deleted it first")
		}
	})

	t.Run("bad request - body not allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/read/"+secretID, strings.NewReader("x"))
		req.Header.Set("X-Passcode", passcode)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", secretID)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)
		if status := rr.Code; status != http.StatusBadRequest {
			t.Errorf("wrong status: got %v want %v", status, http.StatusBadRequest)
		}
	})

	t.Run("bad request - missing passcode header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/read/"+secretID, nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", secretID)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)
		if status := rr.Code; status != http.StatusBadRequest {
			t.Errorf("wrong status: got %v want %v", status, http.StatusBadRequest)
		}
	})

	t.Run("bad request - missing id", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/read/", nil)
		req.Header.Set("X-Passcode", passcode)
		rctx := chi.NewRouteContext()
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)
		if status := rr.Code; status != http.StatusBadRequest {
			t.Errorf("wrong status: got %v want %v", status, http.StatusBadRequest)
		}
	})

	t.Run("internal server error - ReserveAttempt fails", func(t *testing.T) {
		mockRepo.ReserveAttemptFunc = func(ctx context.Context, id string) ([]byte, int64, error) {
			return nil, 0, errors.New("redis connection error")
		}
		req := httptest.NewRequest(http.MethodPost, "/read/"+secretID, nil)
		req.Header.Set("X-Passcode", passcode)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", secretID)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rr := httptest.NewRecorder()
		handler.HandleRead(rr, req)
		if status := rr.Code; status != http.StatusInternalServerError {
			t.Errorf("handler returned wrong status code: got %v want %v",
				status, http.StatusInternalServerError)
		}
	})
}

func TestHandler_HandleCreate_ExpiryOptions(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	testCases := []struct {
		expiry      string
		expectedTTL time.Duration
	}{
		{"1h", time.Hour},
		{"6h", 6 * time.Hour},
		{"1d", 24 * time.Hour},
		{"3d", 72 * time.Hour},
	}

	for _, tc := range testCases {
		t.Run("expiry_"+tc.expiry, func(t *testing.T) {
			var capturedTTL time.Duration
			mockRepo := &mockSecretRepository{
				StoreSecretFunc: func(
					ctx context.Context, id string, secret []byte,
					ttl time.Duration,
				) error {
					capturedTTL = ttl
					return nil
				},
			}
			handler := NewHandler(mockRepo, "", "")

			reqBody := `{"secret":"test","expiry":"` + tc.expiry + `"}`
			req := httptest.NewRequest(
				http.MethodPost, "/create", strings.NewReader(reqBody))
			rr := httptest.NewRecorder()

			handler.HandleCreate(rr, req)

			if rr.Code != http.StatusCreated {
				t.Errorf("expected status %d, got %d", http.StatusCreated, rr.Code)
			}
			if capturedTTL != tc.expectedTTL {
				t.Errorf("expected TTL %v, got %v", tc.expectedTTL, capturedTTL)
			}
		})
	}
}

func TestHandler_HandleCreate_HTTPSDetection(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{
		StoreSecretFunc: func(
			ctx context.Context, id string, secret []byte, ttl time.Duration,
		) error {
			return nil
		},
	}
	handler := NewHandler(mockRepo, "", "")

	t.Run("detects HTTPS from X-Forwarded-Proto header", func(t *testing.T) {
		reqBody := `{"secret":"test"}`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Host = "example.com"
		rr := httptest.NewRecorder()

		handler.HandleCreate(rr, req)

		var res domain.CreateRes
		if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
			t.Fatalf("could not decode response: %v", err)
		}
		if !strings.HasPrefix(res.ReadURL, "https://") {
			t.Errorf("expected HTTPS URL, got %s", res.ReadURL)
		}
	})

	t.Run("uses HTTP when no TLS indicators", func(t *testing.T) {
		reqBody := `{"secret":"test"}`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		req.Host = "example.com"
		rr := httptest.NewRecorder()

		handler.HandleCreate(rr, req)

		var res domain.CreateRes
		if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
			t.Fatalf("could not decode response: %v", err)
		}
		if !strings.HasPrefix(res.ReadURL, "http://") {
			t.Errorf("expected HTTP URL, got %s", res.ReadURL)
		}
	})

	t.Run("uses the canonical host when set", func(t *testing.T) {
		canonical := NewHandler(mockRepo, "", "secret.example.com")
		reqBody := `{"secret":"test"}`
		req := httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(reqBody))
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Host = "attacker.example"
		rr := httptest.NewRecorder()

		canonical.HandleCreate(rr, req)

		var res domain.CreateRes
		if err := json.NewDecoder(rr.Body).Decode(&res); err != nil {
			t.Fatalf("could not decode response: %v", err)
		}
		want := "https://secret.example.com/read/" + res.ID
		if res.ReadURL != want {
			t.Errorf("expected %s, got %s", want, res.ReadURL)
		}
	})
}

func TestHandler_HandleCreate_WhitespaceSecret(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mockRepo := &mockSecretRepository{}
	handler := NewHandler(mockRepo, "", "")

	testCases := []struct {
		name   string
		secret string
	}{
		{"spaces only", "   "},
		{"tabs only", "\t\t"},
		{"newlines only", "\n\n"},
		{"mixed whitespace", "  \t\n  "},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			reqBody := `{"secret":"` + tc.secret + `"}`
			req := httptest.NewRequest(
				http.MethodPost, "/create", strings.NewReader(reqBody))
			rr := httptest.NewRecorder()

			handler.HandleCreate(rr, req)

			if rr.Code != http.StatusBadRequest {
				t.Errorf("expected status %d for whitespace-only secret, got %d",
					http.StatusBadRequest, rr.Code)
			}
		})
	}
}

func TestHandleRead_ConcurrentGuessesStayWithinLimit(t *testing.T) {
	utility.LowerCryptoParamsForTest(t)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	repo := domain.NewRedisRepository(rdb)
	router := NewRouter(NewHandler(repo, "", ""), nil, SecurityHeadersConfig{},
		DefaultRateLimitConfig())

	id := "11111111-2222-3333-4444-555555555555"
	blob, err := utility.Encrypt(context.Background(), []byte("top secret"), "right-pass-code")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.StoreSecret(context.Background(), id, blob, time.Hour); err != nil {
		t.Fatal(err)
	}

	const guesses = 40
	codes := make(chan int, guesses)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range guesses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/read/"+id, nil)
			req.Header.Set("X-Passcode", "wrong-pass-code")
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)
			codes <- rr.Code
		}()
	}
	close(start)
	wg.Wait()
	close(codes)

	checked := 0
	for code := range codes {
		switch code {
		case http.StatusUnauthorized:
			checked++ // the passcode was run against the ciphertext
		case http.StatusTooManyRequests, http.StatusNotFound:
		default:
			t.Errorf("unexpected status %d", code)
		}
	}
	if checked != domain.MaxReadAttempts {
		t.Errorf("%d wrong passcodes were checked, want exactly %d",
			checked, domain.MaxReadAttempts)
	}
	if mr.Exists("secret:" + id) {
		t.Error("secret should be deleted once every attempt has failed")
	}
}
