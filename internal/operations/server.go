package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anYuJia/agentbridge/internal/bridge"
	"github.com/anYuJia/agentbridge/internal/config"
	"go.uber.org/zap"
)

type readinessResponse struct {
	Status   string          `json:"status"`
	Adapters []adapterStatus `json:"adapters,omitempty"`
	Storage  string          `json:"storage,omitempty"`
	Error    string          `json:"error,omitempty"`
}

type adapterStatus struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Healthy bool   `json:"healthy"`
	Error   string `json:"error,omitempty"`
}

// StorageProbe provides storage readiness and the current session count.
type StorageProbe interface {
	Ping(ctx context.Context) error
	CountSessions(ctx context.Context) (int64, error)
}

// Server is the optional HTTP operations server (health / readiness / metrics).
type Server struct {
	cfg       config.OperationsConfig
	service   *bridge.Service
	metrics   *Metrics
	storage   StorageProbe
	logger    *zap.Logger
	draining  atomic.Bool
	started   atomic.Bool
	ready     chan struct{}
	mu        sync.RWMutex
	boundAddr string
}

// Option configures optional Server dependencies.
type Option func(*Server)

// WithStorage attaches a storage readiness probe.
func WithStorage(p StorageProbe) Option {
	return func(s *Server) { s.storage = p }
}

// New constructs an operations Server. Metrics must not be nil when Enabled.
func New(cfg config.OperationsConfig, svc *bridge.Service, metrics *Metrics, logger *zap.Logger, opts ...Option) *Server {
	if logger == nil {
		logger = zap.NewNop()
	}
	s := &Server{cfg: cfg, service: svc, metrics: metrics, logger: logger, ready: make(chan struct{})}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Drain marks the server as not ready and stops accepting new work signals.
func (s *Server) Drain() { s.draining.Store(true) }

// IsDraining reports whether Drain has been called.
func (s *Server) IsDraining() bool { return s.draining.Load() }

// ListenAddr returns the configured listen address (may be host:0).
func (s *Server) ListenAddr() string { return s.cfg.Listen }

// Ready is closed after the TCP listener has bound successfully.
func (s *Server) Ready() <-chan struct{} { return s.ready }

// BoundAddr returns the actual bound address after Start, or empty if not listening.
func (s *Server) BoundAddr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.boundAddr
}

// Config returns the operations config snapshot.
func (s *Server) Config() config.OperationsConfig { return s.cfg }

// Mux builds the HTTP handler for health, readiness, and metrics.
func (s *Server) Mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(s.cfg.HealthPath, s.healthHandler)
	mux.HandleFunc(s.cfg.ReadinessPath, s.readinessHandler)
	if s.metrics != nil {
		mux.Handle(s.cfg.MetricsPath, s.metrics.Handler())
	}
	mux.HandleFunc(s.cfg.DashboardPath, s.dashboardHandler)
	return mux
}

func (s *Server) healthHandler(w http.ResponseWriter, r *http.Request) {
	// Liveness: process is up.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) readinessHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.draining.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(readinessResponse{Status: "draining"})
		return
	}

	resp := readinessResponse{Status: "ready", Storage: "ok"}

	if s.storage != nil {
		if err := s.storage.Ping(r.Context()); err != nil {
			resp.Status = "not_ready"
			resp.Storage = "error"
			resp.Error = err.Error()
		} else if count, err := s.storage.CountSessions(r.Context()); err != nil {
			resp.Status = "not_ready"
			resp.Storage = "error"
			resp.Error = err.Error()
		} else if s.metrics != nil {
			s.metrics.SetSessionsTotal(count)
		}
	}

	if s.service != nil {
		agents := s.service.ListAgents(r.Context())
		for _, a := range agents {
			as := adapterStatus{
				Name:    a.Name,
				Enabled: a.Enabled,
				Healthy: a.Healthy,
			}
			if a.HealthError != "" {
				as.Error = a.HealthError
			}
			resp.Adapters = append(resp.Adapters, as)
			if s.metrics != nil {
				s.metrics.SetAdapterHealth(a.Name, a.Healthy)
			}
			// Only enabled adapters must be healthy for readiness.
			if a.Enabled && !a.Healthy {
				resp.Status = "not_ready"
			}
		}
	}

	if resp.Status != "ready" {
		w.WriteHeader(http.StatusServiceUnavailable)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// Start listens and serves until ctx is cancelled, then shuts down gracefully.
// It blocks until the HTTP server has stopped.
func (s *Server) Start(ctx context.Context) error {
	if !s.started.CompareAndSwap(false, true) {
		return errors.New("operations server already started")
	}
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return fmt.Errorf("operations listen %q: %w", s.cfg.Listen, err)
	}
	httpSrv := &http.Server{
		Handler:           s.Mux(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	s.mu.Lock()
	s.boundAddr = ln.Addr().String()
	s.mu.Unlock()
	close(s.ready)

	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("operations HTTP server starting",
			zap.String("listen", ln.Addr().String()),
			zap.String("dashboard_path", s.cfg.DashboardPath),
			zap.String("health_path", s.cfg.HealthPath),
			zap.String("readiness_path", s.cfg.ReadinessPath),
			zap.String("metrics_path", s.cfg.MetricsPath),
		)
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		s.Drain()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			_ = httpSrv.Close()
			return fmt.Errorf("operations shutdown: %w", err)
		}
		return <-errCh
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("operations server: %w", err)
		}
		return nil
	}
}
