package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
)

func TestRedactURLError(t *testing.T) {
	const password = "s3cretPW"
	for _, raw := range []string{
		"redis://:" + password + "@red is:6379/0",
		"redis://:" + password + "@redis:port/0",
	} {
		_, err := redis.ParseURL(raw)
		if err == nil {
			t.Fatalf("expected %q to fail to parse", raw)
		}
		if msg := redactURLError(err).Error(); strings.Contains(msg, password) {
			t.Errorf("redacted error still contains the password: %s", msg)
		}
	}

	other := errors.New("redis: invalid database number")
	if got := redactURLError(other); got != other {
		t.Errorf("non-URL errors should pass through, got %v", got)
	}
}
