package adapter

import (
	"context"
	"fmt"
	"strings"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/config"
	"go.uber.org/zap"
)

// Descriptor describes a registered adapter for the registry layer.
// This is the lightweight plugin boundary: each built-in adapter is registered
// as a Descriptor at startup. Future external plugins can implement the same
// shape without changing the registry or list_agents path.
type Descriptor struct {
	// Name is the canonical adapter name (e.g. "agy", "claude", "codex").
	Name string
	// Enabled reflects whether the adapter is currently enabled in config.
	Enabled bool
	// Weight is the configured routing weight for this adapter.
	Weight int
	// Capabilities is the adapter's declared capability set.
	Capabilities agent.Capabilities
	// Adapter is the concrete adapter instance.
	Adapter agent.Adapter
}

// Registry is a lightweight collection of adapter descriptors.
// It is not a dynamic plugin loader — it is a clean boundary that
// app.go uses to register built-in adapters and that list_agents /
// routing use to enumerate agents without hardcoding names.
type Registry struct {
	descriptors []Descriptor
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{}
}

// Register adds a descriptor. Duplicate names are rejected.
func (r *Registry) Register(d Descriptor) error {
	name := strings.ToLower(strings.TrimSpace(d.Name))
	if name == "" {
		return fmt.Errorf("adapter name must not be empty")
	}
	for _, existing := range r.descriptors {
		if strings.ToLower(existing.Name) == name {
			return fmt.Errorf("duplicate adapter %q", name)
		}
	}
	d.Name = name
	r.descriptors = append(r.descriptors, d)
	return nil
}

// Descriptors returns all registered descriptors in registration order.
func (r *Registry) Descriptors() []Descriptor {
	out := make([]Descriptor, len(r.descriptors))
	copy(out, r.descriptors)
	return out
}

// Statuses returns AgentStatus slices for agent.NewManager.
func (r *Registry) Statuses() []agent.AgentStatus {
	out := make([]agent.AgentStatus, 0, len(r.descriptors))
	for _, d := range r.descriptors {
		out = append(out, agent.AgentStatus{
			Adapter: d.Adapter,
			Enabled: d.Enabled,
		})
	}
	return out
}

// HasEnabled returns true if at least one adapter is enabled.
func (r *Registry) HasEnabled() bool {
	for _, d := range r.descriptors {
		if d.Enabled {
			return true
		}
	}
	return false
}

// Names returns the names of all registered adapters.
func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.descriptors))
	for _, d := range r.descriptors {
		names = append(names, d.Name)
	}
	return names
}

// RegisterBuiltins registers all built-in adapters from config.
// Callers pass constructor functions so the registry package does not
// hard-import every adapter package — that keeps the dependency graph clean
// and lets app.go control which adapters are wired in.
type BuiltinFactory func(cfg config.Config) (Descriptor, error)

// RegisterBuiltins registers adapters from a list of factories.
// Each factory receives the full config and returns a Descriptor (or an error).
// A factory may return a zero Descriptor with a nil error to skip registration
// (e.g. for adapters that are not compiled in).
func (r *Registry) RegisterBuiltins(cfg config.Config, factories []BuiltinFactory, logger *zap.Logger) error {
	for _, factory := range factories {
		d, err := factory(cfg)
		if err != nil {
			return err
		}
		if d.Name == "" {
			continue // factory opted out
		}
		// Health-check enabled adapters at registration time (warn only).
		if d.Enabled && d.Adapter != nil {
			if err := d.Adapter.HealthCheck(context.Background()); err != nil {
				if logger != nil {
					logger.Warn("adapter health check failed; server will still start",
						zap.String("adapter", d.Name),
						zap.Error(err),
					)
				}
			}
		}
		if err := r.Register(d); err != nil {
			return err
		}
	}
	return nil
}
