package sqlite_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anYuJia/agentbridge/internal/session"
	bridgesqlite "github.com/anYuJia/agentbridge/internal/storage/sqlite"
)

func TestStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, err := bridgesqlite.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	want := session.Session{ID: "id", Agent: "agy", Workspace: "/tmp", CreatedAt: now, UpdatedAt: now}
	if err := store.Create(ctx, want); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendExchange(ctx, want.ID, "question", "answer"); err != nil {
		t.Fatal(err)
	}
	got, err := store.Messages(ctx, want.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Content != "question" || got[1].Content != "answer" {
		t.Fatalf("messages = %#v", got)
	}
}

func TestStoreAcceptsRelativePath(t *testing.T) {
	cwd, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, filepath.Join(t.TempDir(), "relative.db"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := bridgesqlite.Open(context.Background(), relative)
	if err != nil {
		t.Fatalf("Open relative path: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStoreSupportsConcurrentSessions(t *testing.T) {
	ctx := context.Background()
	store, err := bridgesqlite.Open(ctx, filepath.Join(t.TempDir(), "concurrent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const count = 100
	errs := make(chan error, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := fmt.Sprintf("session-%03d", i)
			now := time.Now().UTC()
			if err := store.Create(ctx, session.Session{ID: id, Agent: "agy", Workspace: "/tmp", CreatedAt: now, UpdatedAt: now}); err != nil {
				errs <- err
				return
			}
			if err := store.AppendExchange(ctx, id, "question", "answer"); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent store operation: %v", err)
	}
}

func TestStoreCountsSessions(t *testing.T) {
	ctx := context.Background()
	store, err := bridgesqlite.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Now().UTC()
	for _, id := range []string{"one", "two"} {
		if err := store.Create(ctx, session.Session{ID: id, Agent: "agy", Workspace: "/tmp", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	count, err := store.CountSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("session count = %d, want 2", count)
	}
}
