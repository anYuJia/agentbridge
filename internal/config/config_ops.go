package config

import (
	"errors"
	"fmt"
	"strings"
)

// OperationsConfig configures the optional HTTP operations server.
type OperationsConfig struct {
	Enabled       bool   `yaml:"enabled"`
	Listen        string `yaml:"listen"`
	DashboardPath string `yaml:"dashboard_path"`
	MetricsPath   string `yaml:"metrics_path"`
	HealthPath    string `yaml:"health_path"`
	ReadinessPath string `yaml:"readiness_path"`
}

// DefaultOperations returns safe defaults (disabled).
func DefaultOperations() OperationsConfig {
	return OperationsConfig{
		Enabled:       false,
		Listen:        "127.0.0.1:9090",
		DashboardPath: "/",
		MetricsPath:   "/metrics",
		HealthPath:    "/healthz",
		ReadinessPath: "/readyz",
	}
}

// Validate checks operations server configuration.
func (o OperationsConfig) Validate() error {
	if o.Enabled && strings.TrimSpace(o.Listen) == "" {
		return errors.New("operations.listen must not be empty when operations.enabled is true")
	}
	paths := []struct {
		name string
		path string
	}{
		{name: "dashboard_path", path: o.DashboardPath},
		{name: "metrics_path", path: o.MetricsPath},
		{name: "health_path", path: o.HealthPath},
		{name: "readiness_path", path: o.ReadinessPath},
	}
	seen := make(map[string]string, len(paths))
	for _, item := range paths {
		path := strings.TrimSpace(item.path)
		if path == "" {
			return fmt.Errorf("operations.%s must not be empty", item.name)
		}
		if path != item.path || !strings.HasPrefix(path, "/") {
			return fmt.Errorf("operations.%s must be an absolute HTTP path: %q", item.name, item.path)
		}
		if previous, ok := seen[path]; ok {
			return fmt.Errorf("operations.%s duplicates operations.%s: %q", item.name, previous, path)
		}
		seen[path] = item.name
	}
	return nil
}
