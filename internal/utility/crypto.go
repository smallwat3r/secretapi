package utility

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	saltLen           = 16
	nonceLen          = 12 // GCM standard
	keyLen            = 32 // AES-256
	passcodeWordCount = 3  // number of words in generated passcode
	argonTime         = 1
	argonThreads      = 4
)

// ErrAuthFailed is returned by Decrypt when the passcode does not open the blob.
var ErrAuthFailed = errors.New("auth failed")

// argonMemory is the Argon2id memory cost in KiB (64 MB). It is a variable
// only so tests can lower it, see LowerCryptoParamsForTest.
var argonMemory uint32 = 64 * 1024

// argonSem caps concurrent key derivations. Each one allocates argonMemory,
// so without a cap a burst of requests could exhaust memory regardless of the
// per-IP rate limit. GOMAXPROCS follows the container's CPU quota, unlike
// NumCPU which counts every CPU of the host, and operators can lower it with
// the GOMAXPROCS environment variable to fit a tight memory limit.
var argonSem = make(chan struct{}, runtime.GOMAXPROCS(0))

func GeneratePasscode() (string, error) {
	words := make([]string, 0, passcodeWordCount)
	for i := 0; i < passcodeWordCount; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(Wordlist))))
		if err != nil {
			return "", err
		}
		words = append(words, Wordlist[n.Int64()])
	}
	return strings.Join(words, "-"), nil
}

// deriveKey waits for a free derivation slot, or gives up once ctx is done so
// abandoned requests do not stay queued. A derivation that has started always
// runs to completion.
func deriveKey(ctx context.Context, passcode string, salt []byte) ([]byte, error) {
	select {
	case argonSem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-argonSem }()
	return argon2.IDKey([]byte(passcode), salt, argonTime, argonMemory, argonThreads, keyLen), nil
}

// zeroBytes overwrites a byte slice with zeros to clear sensitive data from memory.
func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// Encrypt seals plaintext under a key derived from passcode. It returns
// ctx.Err() if ctx is done before a key derivation slot frees up.
func Encrypt(ctx context.Context, plaintext []byte, passcode string) ([]byte, error) {
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, fmt.Errorf("salt: %w", err)
	}
	key, err := deriveKey(ctx, passcode, salt)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(key) // Clear key from memory after use

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("gcm: %w", err)
	}
	nonce := make([]byte, nonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("nonce: %w", err)
	}

	ct := gcm.Seal(nil, nonce, plaintext, nil)

	// store as base64(salt|nonce|ciphertext) with a "v1:" prefix.
	raw := make([]byte, 0, len(salt)+len(nonce)+len(ct))
	raw = append(raw, salt...)
	raw = append(raw, nonce...)
	raw = append(raw, ct...)

	out := "v1:" + base64.StdEncoding.EncodeToString(raw)
	return []byte(out), nil
}

// Decrypt opens a blob produced by Encrypt. It returns ErrAuthFailed when the
// passcode is wrong, and ctx.Err() if ctx is done before a key derivation slot
// frees up.
func Decrypt(ctx context.Context, blob []byte, passcode string) ([]byte, error) {
	s := string(blob)
	if !strings.HasPrefix(s, "v1:") {
		return nil, errors.New("unsupported format")
	}
	b64 := strings.TrimPrefix(s, "v1:")
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("b64: %w", err)
	}
	if len(raw) < saltLen+nonceLen+1 {
		return nil, errors.New("blob too short")
	}

	salt := raw[:saltLen]
	nonce := raw[saltLen : saltLen+nonceLen]
	ct := raw[saltLen+nonceLen:]

	key, err := deriveKey(ctx, passcode, salt)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(key) // Clear key from memory after use

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("gcm: %w", err)
	}
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, ErrAuthFailed
	}
	return pt, nil
}
