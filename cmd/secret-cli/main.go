package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/smallwat3r/secretapi/internal/domain"
	"github.com/smallwat3r/secretapi/internal/version"

	"golang.org/x/term"
)

const defaultBaseURL = "https://secret.smallwat3r.com"

const (
	maxRetries    = 5
	maxRedirects  = 10
	retryDelay    = 1 * time.Second
	clientTimeout = 30 * time.Second
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	baseURL := os.Getenv("SECRET_API_URL")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}

	switch os.Args[1] {
	case "create":
		if len(os.Args) > 4 {
			fmt.Fprintf(os.Stderr, "Usage: %s create [secret|-] [expiry]\n", os.Args[0])
			os.Exit(1)
		}
		secret, expiry := "-", ""
		if len(os.Args) >= 3 {
			secret = os.Args[2]
		}
		if len(os.Args) == 4 {
			expiry = os.Args[3]
		}
		// Reading from stdin keeps the secret out of the shell history.
		if secret == "-" {
			secret = readStdin()
		}
		createSecret(baseURL, secret, expiry)
	case "read":
		if len(os.Args) != 3 && len(os.Args) != 4 {
			fmt.Fprintf(os.Stderr, "Usage: %s read <url> [passcode]\n", os.Args[0])
			os.Exit(1)
		}
		urlArg := os.Args[2]
		passcode := ""
		if len(os.Args) == 4 {
			passcode = os.Args[3]
		} else {
			passcode = readPasscode()
		}
		readSecret(urlArg, passcode)
	case "version", "--version":
		fmt.Printf("secret-cli %s\n", version.String())
	case "help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf("Usage: %s <command> [arguments]\n", os.Args[0])
	fmt.Println("A simple CLI to create and read secrets.")
	fmt.Println("\nCommands:")
	fmt.Printf("  create [secret|-] [expiry] Create a new secret (expiry: %s)\n",
		strings.Join(domain.ExpiryOptions, ", "))
	fmt.Println("                             Omit the secret or pass - to read it from stdin")
	fmt.Println("  read <url> [passcode]      Read a secret, prompts for the passcode if omitted")
	fmt.Println("  version                    Show the CLI version")
	fmt.Println("  help                       Show this help message")
	fmt.Println("\nEnvironment variables:")
	fmt.Println("  SECRET_API_URL             Set the base URL for the secret API")
	fmt.Println("                             (default: https://secret.smallwat3r.com)")
}

func readStdin() string {
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		log.Fatalf("failed to read stdin: %v", err)
	}
	return string(b)
}

// readPasscode prompts for the passcode, without echoing it when stdin is a
// terminal.
func readPasscode() string {
	fmt.Fprint(os.Stderr, "Passcode: ")
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return readLine()
	}
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		log.Fatalf("failed to read passcode: %v", err)
	}
	return strings.TrimSpace(string(b))
}

func readLine() string {
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		log.Fatalf("failed to read passcode: %v", err)
	}
	return strings.TrimSpace(line)
}

// isLoopback reports whether host is this machine, where plain http is fine.
func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

// checkTransport refuses plain http to anything but this machine, as the
// secret or the passcode would otherwise cross the network unencrypted.
func checkTransport(u *url.URL) error {
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopback(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("refusing to send secrets over plain http to %s, use https", u.Host)
	default:
		return fmt.Errorf("unsupported URL scheme %q, use https", u.Scheme)
	}
}

// checkRedirect only follows redirects that stay on the same host over an
// allowed transport, since Go copies custom headers such as X-Passcode onto
// the redirected request.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if !strings.EqualFold(req.URL.Hostname(), via[0].URL.Hostname()) {
		return fmt.Errorf("refusing to follow a redirect to another host: %s", req.URL.Host)
	}
	return checkTransport(req.URL)
}

// sanitizeForTerminal escapes control characters other than tabs and line
// breaks, so text from the server cannot send escape sequences to the
// terminal.
func sanitizeForTerminal(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			fmt.Fprintf(&b, "\\x%02x", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// parseServerURL parses a URL given by the user and checks its transport.
func parseServerURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if err := checkTransport(u); err != nil {
		return nil, err
	}
	return u, nil
}

// doRequestWithRetry handles retries for serverless instances that may need to wake up.
func doRequestWithRetry(req *http.Request) (*http.Response, error) {
	client := &http.Client{Timeout: clientTimeout, CheckRedirect: checkRedirect}

	for i := 0; i < maxRetries; i++ {
		if i > 0 {
			log.Printf("server returned 502, retrying in %v... (%d/%d)",
				retryDelay, i, maxRetries-1)
			time.Sleep(retryDelay)
		}

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode != http.StatusBadGateway {
			return resp, nil
		}

		_ = resp.Body.Close()
	}

	return nil, fmt.Errorf("server unavailable after %d retries", maxRetries)
}

func createSecret(baseURL, secret, expiry string) {
	if _, err := parseServerURL(baseURL); err != nil {
		log.Fatalf("invalid SECRET_API_URL: %v", err)
	}

	reqBody, err := json.Marshal(domain.CreateReq{Secret: secret, Expiry: expiry})
	if err != nil {
		log.Fatalf("failed to marshal request: %v", err)
	}

	req, err := http.NewRequest("POST", baseURL+"/create", bytes.NewReader(reqBody))
	if err != nil {
		log.Fatalf("failed to create request: %v", err)
	}
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(reqBody)), nil
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := doRequestWithRetry(req)
	if err != nil {
		log.Fatalf("failed to create secret: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		log.Fatalf("failed to create secret: status %d, body: %s",
			resp.StatusCode, sanitizeForTerminal(string(body)))
	}

	var createRes domain.CreateRes
	if err := json.NewDecoder(resp.Body).Decode(&createRes); err != nil {
		log.Fatalf("failed to decode response: %v", err)
	}

	fmt.Println("Your secret is ready to share:")
	fmt.Printf("URL: %s\n", sanitizeForTerminal(createRes.ReadURL))
	fmt.Printf("Passcode: %s\n", sanitizeForTerminal(createRes.Passcode))
	fmt.Printf("Expires: %s\n", createRes.ExpiresAt.Format(time.RFC1123))
}

func readSecret(rawURL, passcode string) {
	rawURL = strings.TrimRight(rawURL, "/")

	// Force https for the production domain to avoid redirects
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		log.Fatalf("failed to parse URL: %v", err)
	}
	if parsedURL.Scheme == "http" && strings.Contains(parsedURL.Host, "smallwat3r.com") {
		parsedURL.Scheme = "https"
		rawURL = parsedURL.String()
	}
	if err := checkTransport(parsedURL); err != nil {
		log.Fatalf("invalid URL: %v", err)
	}

	req, err := http.NewRequest("POST", rawURL, nil)
	if err != nil {
		log.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("X-Passcode", passcode)
	req.Header.Set("Accept", "application/json")

	resp, err := doRequestWithRetry(req)
	if err != nil {
		log.Fatalf("failed to read secret: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		log.Fatalf("failed to read secret: status %d, body: %s",
			resp.StatusCode, sanitizeForTerminal(string(body)))
	}

	var readRes domain.ReadRes
	if err := json.NewDecoder(resp.Body).Decode(&readRes); err != nil {
		log.Fatalf("failed to decode response: %v", err)
	}

	// Piped output keeps the secret byte for byte, a terminal gets control
	// characters escaped.
	secret := readRes.Secret
	if term.IsTerminal(int(os.Stdout.Fd())) {
		secret = sanitizeForTerminal(secret)
	}
	fmt.Println(secret)
}
