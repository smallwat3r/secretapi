package domain

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestRepo(t *testing.T) (*redisRepository, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return &redisRepository{rdb: rdb}, mr
}

func TestRepository_StoreReserveDelete(t *testing.T) {
	repo, _ := newTestRepo(t)
	ctx := context.Background()

	if _, _, err := repo.ReserveAttempt(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := repo.StoreSecret(ctx, "id", []byte("blob"), time.Hour); err != nil {
		t.Fatalf("store: %v", err)
	}
	got, n, err := repo.ReserveAttempt(ctx, "id")
	if err != nil || string(got) != "blob" || n != 1 {
		t.Fatalf("reserve: got %q, attempt %d, %v", got, n, err)
	}

	deleted, err := repo.DeleteSecret(ctx, "id")
	if err != nil || !deleted {
		t.Fatalf("first delete: deleted=%v err=%v", deleted, err)
	}
	// A second delete must report the key as already gone, this is what
	// stops two concurrent readers both receiving the secret.
	deleted, err = repo.DeleteSecret(ctx, "id")
	if err != nil || deleted {
		t.Fatalf("second delete: deleted=%v err=%v", deleted, err)
	}
}

func TestRepository_ReserveAttempt(t *testing.T) {
	repo, mr := newTestRepo(t)
	ctx := context.Background()

	if err := repo.StoreSecret(ctx, "id", []byte("blob"), time.Hour); err != nil {
		t.Fatalf("store: %v", err)
	}

	for want := int64(1); want <= MaxReadAttempts; want++ {
		blob, n, err := repo.ReserveAttempt(ctx, "id")
		if err != nil || n != want || string(blob) != "blob" {
			t.Fatalf("attempt %d: got %q, attempt %d, %v", want, blob, n, err)
		}
	}
	if ttl := mr.TTL(attemptsKey("id")); ttl <= 0 || ttl > time.Hour {
		t.Errorf("attempts counter TTL not aligned with secret: %v", ttl)
	}

	// Every attempt is taken, so further ones are refused without the
	// counter growing, and the blob is not handed out.
	for range 3 {
		blob, n, err := repo.ReserveAttempt(ctx, "id")
		if !errors.Is(err, ErrTooManyAttempts) || blob != nil || n != MaxReadAttempts {
			t.Fatalf("over the limit: got %q, attempt %d, %v", blob, n, err)
		}
	}
	if got, _ := mr.Get(attemptsKey("id")); got != "3" {
		t.Errorf("counter inflated by refused attempts: %q", got)
	}

	// Deleting the secret clears the counter too.
	if _, err := repo.DeleteSecret(ctx, "id"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if mr.Exists(redisKey("id")) || mr.Exists(attemptsKey("id")) {
		t.Fatal("secret and counter should both be deleted")
	}

	// Attempts against a missing secret are not counted.
	if _, _, err := repo.ReserveAttempt(ctx, "id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing secret: got %v", err)
	}
	if mr.Exists(attemptsKey("id")) {
		t.Fatal("counter must not be created for a missing secret")
	}
}
