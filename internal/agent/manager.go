package agent

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

var ErrAdapterNotFound = errors.New("agent adapter not found")

// AgentStatus holds an adapter and its enabled state.
type AgentStatus struct {
	Adapter Adapter
	Enabled bool
}

// Manager owns the adapter registry and bounds total concurrent CLI processes.
type Manager struct {
	adapters map[string]Adapter
	enabled  map[string]bool
	workers  chan struct{}
}

// Adapter is implemented by every CLI integration.
type Adapter interface {
	Name() string
	Capabilities() Capabilities
	HealthCheck(context.Context) error
	Execute(context.Context, Request) (Response, error)
	Stream(context.Context, Request) Stream
}

func NewManager(maxConcurrent int, statuses []AgentStatus) (*Manager, error) {
	if maxConcurrent < 1 {
		return nil, fmt.Errorf("max concurrent agents must be positive")
	}
	m := &Manager{
		adapters: make(map[string]Adapter, len(statuses)),
		enabled:  make(map[string]bool, len(statuses)),
		workers:  make(chan struct{}, maxConcurrent),
	}
	for _, s := range statuses {
		a := s.Adapter
		name := strings.ToLower(strings.TrimSpace(a.Name()))
		if name == "" {
			return nil, fmt.Errorf("adapter name must not be empty")
		}
		if _, exists := m.adapters[name]; exists {
			return nil, fmt.Errorf("duplicate adapter %q", name)
		}
		m.adapters[name] = a
		m.enabled[name] = s.Enabled
	}
	return m, nil
}

func (m *Manager) IsEnabled(name string) bool {
	return m.enabled[strings.ToLower(strings.TrimSpace(name))]
}


func (m *Manager) Adapter(name string) (Adapter, error) {
	a, ok := m.adapters[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, fmt.Errorf("%w: %q (available: %s)", ErrAdapterNotFound, name, strings.Join(m.Names(), ", "))
	}
	return a, nil
}

func (m *Manager) Names() []string {
	names := make([]string, 0, len(m.adapters))
	for name := range m.adapters {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (m *Manager) Stream(ctx context.Context, name string, request Request) (Stream, error) {
	a, err := m.Adapter(name)
	if err != nil {
		return Stream{}, err
	}
	if !m.IsEnabled(name) {
		return Stream{}, fmt.Errorf("agent adapter %q is disabled", name)
	}

	select {
	case m.workers <- struct{}{}:
	case <-ctx.Done():
		return Stream{}, ctx.Err()
	}

	upstream := a.Stream(ctx, request)
	events := make(chan Event)
	errs := make(chan error, 1)
	go func() {
		defer close(events)
		defer close(errs)
		defer func() { <-m.workers }()
		for upstream.Events != nil || upstream.Err != nil {
			select {
			case event, ok := <-upstream.Events:
				if !ok {
					upstream.Events = nil
					continue
				}
				select {
				case events <- event:
				case <-ctx.Done():
					errs <- ctx.Err()
					return
				}
			case err, ok := <-upstream.Err:
				if !ok {
					upstream.Err = nil
					continue
				}
				if err != nil {
					errs <- err
				}
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			}
		}
	}()
	return Stream{Events: events, Err: errs}, nil
}
