package idempotency

import (
	"context"
	"testing"
	"time"
)

func TestMemoryStoreDuplicateKeySkipped(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	seen, err := store.Seen(ctx, "event-1", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if seen {
		t.Fatal("new key should not be seen")
	}

	if err := store.Mark(ctx, "event-1"); err != nil {
		t.Fatal(err)
	}
	seen, err = store.Seen(ctx, "event-1", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatal("duplicate key should be seen")
	}
}

func TestMemoryStoreNewKeyProcessed(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	if err := store.Mark(ctx, "event-1"); err != nil {
		t.Fatal(err)
	}
	seen, err := store.Seen(ctx, "event-2", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if seen {
		t.Fatal("different key should not be seen")
	}
}
