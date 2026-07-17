package session

import (
	"context"
	"testing"
)

type memoryStore struct {
	sessions map[string]Session
	messages map[string][]Message
}

func newMemoryStore() *memoryStore {
	return &memoryStore{sessions: map[string]Session{}, messages: map[string][]Message{}}
}
func (s *memoryStore) Create(_ context.Context, v Session) error { s.sessions[v.ID] = v; return nil }
func (s *memoryStore) Get(_ context.Context, id string) (Session, error) {
	v, ok := s.sessions[id]
	if !ok {
		return Session{}, ErrNotFound
	}
	return v, nil
}
func (s *memoryStore) Messages(_ context.Context, id string, limit int) ([]Message, error) {
	v := s.messages[id]
	if len(v) > limit {
		v = v[len(v)-limit:]
	}
	return v, nil
}
func (s *memoryStore) AppendExchange(_ context.Context, id, user, assistant string) error {
	s.messages[id] = append(s.messages[id], Message{Role: "user", Content: user}, Message{Role: "assistant", Content: assistant})
	return nil
}
func (s *memoryStore) Close() error { return nil }

func TestManagerContinuesSession(t *testing.T) {
	store := newMemoryStore()
	m := NewManager(store, 10, 1000)
	first, err := m.Prepare(context.Background(), "", "agy", "/project", "first")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Commit(context.Background(), first, "answer"); err != nil {
		t.Fatal(err)
	}
	second, err := m.Prepare(context.Background(), first.Session.ID, "agy", "/project", "second")
	if err != nil {
		t.Fatal(err)
	}
	if second.AdapterPrompt == second.UserPrompt {
		t.Fatal("prior exchange was not included")
	}
}
