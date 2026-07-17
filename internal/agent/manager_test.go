package agent_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anYuJia/agentbridge/internal/adapter"
	"github.com/anYuJia/agentbridge/internal/agent"
)

type stubAdapter struct{ name string }

var _ adapter.Adapter = (*stubAdapter)(nil)

func (s *stubAdapter) Name() string                      { return s.name }
func (s *stubAdapter) Capabilities() agent.Capabilities  { return agent.Capabilities{} }
func (s *stubAdapter) HealthCheck(context.Context) error { return nil }
func (s *stubAdapter) Execute(context.Context, agent.Request) (agent.Response, error) {
	return agent.Response{}, nil
}

type concurrencyAdapter struct {
	active atomic.Int32
	peak   atomic.Int32
}

func (*concurrencyAdapter) Name() string                      { return "bounded" }
func (*concurrencyAdapter) Capabilities() agent.Capabilities  { return agent.Capabilities{} }
func (*concurrencyAdapter) HealthCheck(context.Context) error { return nil }
func (*concurrencyAdapter) Execute(context.Context, agent.Request) (agent.Response, error) {
	return agent.Response{}, nil
}
func (a *concurrencyAdapter) Stream(context.Context, agent.Request) agent.Stream {
	events := make(chan agent.Event)
	errs := make(chan error)
	go func() {
		active := a.active.Add(1)
		for {
			peak := a.peak.Load()
			if active <= peak || a.peak.CompareAndSwap(peak, active) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		a.active.Add(-1)
		close(events)
		close(errs)
	}()
	return agent.Stream{Events: events, Err: errs}
}
func (s *stubAdapter) Stream(context.Context, agent.Request) agent.Stream {
	events := make(chan agent.Event)
	errs := make(chan error)
	close(events)
	close(errs)
	return agent.Stream{Events: events, Err: errs}
}

func TestManagerAdapterLookup(t *testing.T) {
	m, err := agent.NewManager(2, []agent.AgentStatus{{Adapter: &stubAdapter{name: "agy"}, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Adapter("agy"); err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if _, err := m.Adapter("claude"); !errors.Is(err, agent.ErrAdapterNotFound) {
		t.Fatalf("missing adapter error = %v", err)
	}
}

func TestManagerBoundsConcurrency(t *testing.T) {
	a := &concurrencyAdapter{}
	m, err := agent.NewManager(3, []agent.AgentStatus{{Adapter: a, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stream, err := m.Stream(context.Background(), "bounded", agent.Request{})
			if err != nil {
				t.Errorf("Stream: %v", err)
				return
			}
			for range stream.Events {
			}
			for err := range stream.Err {
				if err != nil {
					t.Errorf("stream error: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	if peak := a.peak.Load(); peak > 3 {
		t.Fatalf("peak concurrency = %d, want <= 3", peak)
	}
}
