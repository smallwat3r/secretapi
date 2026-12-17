package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smallwat3r/secretapi/internal/domain"
)

func TestCreateSecret(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/create" {
			t.Errorf("Expected to request '/create', got: %s", r.URL.Path)
		}
		if r.Method != "POST" {
			t.Errorf("Expected 'POST' method, got: %s", r.Method)
		}
		w.WriteHeader(http.StatusCreated)
		// Use a map to simulate the exact JSON response from the server
		response := map[string]interface{}{
			"id":         "test-id",
			"passcode":   "test-passcode",
			"expires_at": time.Now().Add(24 * time.Hour),
			"read_url":   "http://localhost/read/test-id",
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	createSecret(server.URL, "test-secret", "")

	_ = w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	os.Stdout = oldStdout

	if !strings.Contains(buf.String(), "URL:") {
		t.Errorf("Expected output to contain 'URL:', got '%s'", buf.String())
	}
	if !strings.Contains(buf.String(), "Passcode:") {
		t.Errorf("Expected output to contain 'Passcode:', got '%s'", buf.String())
	}
	if !strings.Contains(buf.String(), "Expires:") {
		t.Errorf("Expected output to contain 'Expires:', got '%s'", buf.String())
	}
}

func TestReadSecret(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/read/") {
			t.Errorf("Expected to request '/read/:key', got: %s", r.URL.Path)
		}
		if r.Method != "POST" {
			t.Errorf("Expected 'POST' method, got: %s", r.Method)
		}
		if r.Header.Get("X-Passcode") != "test-passcode" {
			t.Errorf("Expected 'X-Passcode' header to be 'test-passcode', got: %s",
				r.Header.Get("X-Passcode"))
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Expected 'Accept' header to be 'application/json', got: %s",
				r.Header.Get("Accept"))
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(domain.ReadRes{
			Secret: "test-secret",
		})
	}))
	defer server.Close()

	testCases := []struct {
		name string
		url  string
	}{
		{"without trailing slash", server.URL + "/read/test-id"},
		{"with trailing slash", server.URL + "/read/test-id/"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			oldStdout := os.Stdout
			r, w, _ := os.Pipe()
			os.Stdout = w

			readSecret(tc.url, "test-passcode")

			_ = w.Close()
			var buf bytes.Buffer
			_, _ = io.Copy(&buf, r)
			os.Stdout = oldStdout

			expected := "test-secret\n"
			if buf.String() != expected {
				t.Errorf("expected output '%s', got '%s'",
					expected, buf.String())
			}
		})
	}
}

func TestPrintUsage(t *testing.T) {
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	printUsage()

	_ = w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	os.Stdout = oldStdout

	if !strings.Contains(buf.String(), "Usage:") {
		t.Errorf("Expected output to contain 'Usage:', got '%s'", buf.String())
	}
	if !strings.Contains(buf.String(), "create") {
		t.Errorf("Expected output to contain 'create', got '%s'", buf.String())
	}
	if !strings.Contains(buf.String(), "read") {
		t.Errorf("Expected output to contain 'read', got '%s'", buf.String())
	}
	if !strings.Contains(buf.String(), "help") {
		t.Errorf("Expected output to contain 'help', got '%s'", buf.String())
	}
	if !strings.Contains(buf.String(), "version") {
		t.Errorf("Expected output to contain 'version', got '%s'", buf.String())
	}
}

func TestCheckTransport(t *testing.T) {
	cases := []struct {
		raw string
		ok  bool
	}{
		{"https://secret.example.com/read/x", true},
		{"http://localhost:8080/read/x", true},
		{"http://127.0.0.1:8080/read/x", true},
		{"http://[::1]:8080/read/x", true},
		{"http://secret.example.com/read/x", false},
		{"http://10.0.0.5:8080/read/x", false},
		{"ftp://secret.example.com/read/x", false},
	}
	for _, c := range cases {
		u, err := url.Parse(c.raw)
		if err != nil {
			t.Fatalf("parse %q: %v", c.raw, err)
		}
		if err := checkTransport(u); (err == nil) != c.ok {
			t.Errorf("checkTransport(%q) = %v, want ok=%v", c.raw, err, c.ok)
		}
	}
}

func TestRedirectToAnotherHostKeepsThePasscode(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Passcode") != "" {
			leaked.Store(true)
		}
	}))
	defer other.Close()

	// Same machine, different host name, so the client sees another host.
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1) + "/read/x"
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	req, err := http.NewRequest(http.MethodPost, origin.URL+"/read/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Passcode", "test-passcode")
	resp, err := doRequestWithRetry(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected the cross-host redirect to be refused")
	}
	if leaked.Load() {
		t.Fatal("passcode was sent to the redirect target")
	}
}

func TestSanitizeForTerminal(t *testing.T) {
	// U+009B is the 8-bit CSI, a lone 0x9b byte is invalid UTF-8 and is
	// replaced rather than passed through.
	got := sanitizeForTerminal("line one\n\ttab\x1b]52;c;ZXZpbA==\x07\u009b\x9bend")
	want := "line one\n\ttab\\x1b]52;c;ZXZpbA==\\x07\\x9b\uFFFDend"
	if got != want {
		t.Errorf("sanitizeForTerminal() = %q, want %q", got, want)
	}
}
