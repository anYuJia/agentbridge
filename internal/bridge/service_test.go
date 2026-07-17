package bridge

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/config"
	"github.com/anYuJia/agentbridge/internal/router"
	"github.com/anYuJia/agentbridge/internal/session"
	"github.com/anYuJia/agentbridge/internal/workspace"
)

type testStore struct {
	mu       sync.Mutex
	sessions map[string]session.Session
	messages map[string][]session.Message
}

func newTestStore() *testStore {
	return &testStore{sessions: map[string]session.Session{}, messages: map[string][]session.Message{}}
}

func (s *testStore) Create(_ context.Context, value session.Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[value.ID] = value
	return nil
}

func (s *testStore) Get(_ context.Context, id string) (session.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.sessions[id]
	if !ok {
		return session.Session{}, session.ErrNotFound
	}
	return value, nil
}

func (s *testStore) Messages(_ context.Context, id string, limit int) ([]session.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	values := append([]session.Message(nil), s.messages[id]...)
	if limit >= 0 && len(values) > limit {
		values = values[len(values)-limit:]
	}
	return values, nil
}

func (s *testStore) AppendExchange(_ context.Context, id, user, assistant string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages[id] = append(s.messages[id],
		session.Message{Role: "user", Content: user},
		session.Message{Role: "assistant", Content: assistant},
	)
	return nil
}

func (s *testStore) Close() error { return nil }

type blockingAdapter struct {
	started     chan struct{}
	release     chan struct{}
	startedOnce sync.Once
}

func newBlockingAdapter() *blockingAdapter {
	return &blockingAdapter{started: make(chan struct{}), release: make(chan struct{})}
}

func (a *blockingAdapter) Name() string { return "test" }
func (a *blockingAdapter) Capabilities() agent.Capabilities {
	return agent.Capabilities{CodeReview: true, ArchitectureReview: true, Research: true, Streaming: true}
}
func (a *blockingAdapter) HealthCheck(context.Context) error { return nil }
func (a *blockingAdapter) Execute(context.Context, agent.Request) (agent.Response, error) {
	return agent.Response{}, errors.New("not used")
}
func (a *blockingAdapter) Stream(ctx context.Context, _ agent.Request) agent.Stream {
	events := make(chan agent.Event, 1)
	errs := make(chan error, 1)
	go func() {
		defer close(events)
		defer close(errs)
		a.startedOnce.Do(func() { close(a.started) })
		select {
		case <-a.release:
			events <- agent.Event{Type: agent.EventText, Message: "done"}
		case <-ctx.Done():
			errs <- ctx.Err()
		}
	}()
	return agent.Stream{Events: events, Err: errs}
}

func newDrainTestService(t *testing.T, adapter agent.Adapter) (*Service, string) {
	t.Helper()
	root := t.TempDir()
	validator, err := workspace.NewValidator(true, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := agent.NewManager(4, []agent.AgentStatus{{Adapter: adapter, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Routing.Weights = map[string]int{adapter.Name(): 100}
	r := router.New(manager, cfg.Routing)
	sessions := session.NewManager(newTestStore(), 10, 4096)
	return NewService(manager, sessions, validator, 5*time.Second, r, cfg), root
}

func askTestAgent(ctx context.Context, service *Service, workspace string) (agent.Response, error) {
	return service.Ask(ctx, AskRequest{
		Agent: "test", Strategy: "manual", TaskType: "general",
		Prompt: "work", Workspace: workspace,
	}, nil)
}

type recordedRequestMetric struct {
	agent    string
	taskType string
	status   string
}

type recordingMetrics struct {
	mu       sync.Mutex
	requests []recordedRequestMetric
}

func (m *recordingMetrics) IncRequest(agent, taskType, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append(m.requests, recordedRequestMetric{agent: agent, taskType: taskType, status: status})
}

func (m *recordingMetrics) RecordDuration(string, string, float64) {}
func (m *recordingMetrics) IncStreamEvent(string, string)          {}
func (m *recordingMetrics) IncActiveRequests()                     {}
func (m *recordingMetrics) DecActiveRequests()                     {}

func (m *recordingMetrics) lastRequest() recordedRequestMetric {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.requests) == 0 {
		return recordedRequestMetric{}
	}
	return m.requests[len(m.requests)-1]
}

func TestDrainWaitsForAcceptedRequestsAndRejectsNewWork(t *testing.T) {
	adapter := newBlockingAdapter()
	service, root := newDrainTestService(t, adapter)
	result := make(chan error, 1)
	go func() {
		_, err := askTestAgent(context.Background(), service, root)
		result <- err
	}()
	select {
	case <-adapter.started:
	case <-time.After(time.Second):
		t.Fatal("adapter did not start")
	}

	service.Drain()
	if _, err := askTestAgent(context.Background(), service, root); err == nil || !strings.Contains(err.Error(), "draining") {
		t.Fatalf("new request during drain error = %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := service.WaitForDrain(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitForDrain error = %v, want deadline exceeded", err)
	}

	close(adapter.release)
	if err := <-result; err != nil {
		t.Fatalf("accepted request failed during drain: %v", err)
	}
	doneCtx, doneCancel := context.WithTimeout(context.Background(), time.Second)
	defer doneCancel()
	if err := service.WaitForDrain(doneCtx); err != nil {
		t.Fatalf("WaitForDrain after completion: %v", err)
	}
}

func TestForceCancelStopsAcceptedRequest(t *testing.T) {
	adapter := newBlockingAdapter()
	service, root := newDrainTestService(t, adapter)
	result := make(chan error, 1)
	go func() {
		_, err := askTestAgent(context.Background(), service, root)
		result <- err
	}()
	select {
	case <-adapter.started:
	case <-time.After(time.Second):
		t.Fatal("adapter did not start")
	}
	service.Drain()
	service.ForceCancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("forced request error = %v, want canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("forced request did not stop")
	}
}

func TestUpdateRoutingConcurrentWithListAgents(t *testing.T) {
	adapter := newBlockingAdapter()
	service, _ := newDrainTestService(t, adapter)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 500; i++ {
			service.UpdateRouting(config.RoutingConfig{DefaultStrategy: "auto", Weights: map[string]int{"test": i}})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 500; i++ {
			_ = service.ListAgents(context.Background())
		}
	}()
	wg.Wait()
}

func TestMetricsLabelsAreBoundedBeforeRouting(t *testing.T) {
	adapter := newBlockingAdapter()
	service, root := newDrainTestService(t, adapter)
	metrics := &recordingMetrics{}
	service.SetMetrics(metrics)

	_, err := service.Ask(context.Background(), AskRequest{
		Agent:     "user-supplied-agent-name",
		Strategy:  "manual",
		TaskType:  "user-supplied-task-type",
		Prompt:    "work",
		Workspace: root,
	}, nil)
	if err == nil {
		t.Fatal("expected routing error")
	}
	got := metrics.lastRequest()
	if got.agent != "unrouted" {
		t.Fatalf("agent metric label = %q, want unrouted", got.agent)
	}
	if got.taskType != "invalid" {
		t.Fatalf("task_type metric label = %q, want invalid", got.taskType)
	}
	if got.status != "error" {
		t.Fatalf("status metric label = %q, want error", got.status)
	}
}
