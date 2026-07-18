package operations

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/bridge"
	"github.com/anYuJia/agentbridge/internal/config"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"go.uber.org/zap"
)

func TestServerDisabledByDefault(t *testing.T) {
	cfg := config.Default().Operations
	if cfg.Enabled {
		t.Fatal("operations.enabled must default to false")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled config should validate: %v", err)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.OperationsConfig
		want string
	}{
		{"empty listen", config.OperationsConfig{Enabled: true, Listen: "", DashboardPath: "/", HealthPath: "/h", ReadinessPath: "/r", MetricsPath: "/m"}, "listen must not be empty"},
		{"non-slash dashboard", config.OperationsConfig{Enabled: true, Listen: ":9090", DashboardPath: "dashboard", HealthPath: "/h", ReadinessPath: "/r", MetricsPath: "/m"}, "dashboard_path must be an absolute HTTP path"},
		{"non-slash health", config.OperationsConfig{Enabled: true, Listen: ":9090", DashboardPath: "/", HealthPath: "h", ReadinessPath: "/r", MetricsPath: "/m"}, "health_path must be an absolute HTTP path"},
		{"empty readiness", config.OperationsConfig{Enabled: true, Listen: ":9090", DashboardPath: "/", HealthPath: "/h", ReadinessPath: "", MetricsPath: "/m"}, "readiness_path must not be empty"},
		{"non-slash metrics", config.OperationsConfig{Enabled: true, Listen: ":9090", DashboardPath: "/", HealthPath: "/h", ReadinessPath: "/r", MetricsPath: "m"}, "metrics_path must be an absolute HTTP path"},
		{"duplicate dashboard metrics", config.OperationsConfig{Enabled: true, Listen: ":9090", DashboardPath: "/m", HealthPath: "/h", ReadinessPath: "/r", MetricsPath: "/m"}, "duplicates"},
		{"valid", config.OperationsConfig{Enabled: true, Listen: ":9090", DashboardPath: "/", HealthPath: "/h", ReadinessPath: "/r", MetricsPath: "/m"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if tt.want == "" && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("got error %v, want %q", err, tt.want)
			}
		})
	}
}

type fakeAdapter struct {
	name   string
	health error
}

func (f *fakeAdapter) Name() string                     { return f.name }
func (f *fakeAdapter) Capabilities() agent.Capabilities { return agent.Capabilities{CodeReview: true} }
func (f *fakeAdapter) HealthCheck(context.Context) error {
	return f.health
}
func (f *fakeAdapter) Execute(context.Context, agent.Request) (agent.Response, error) {
	return agent.Response{}, nil
}
func (f *fakeAdapter) Stream(context.Context, agent.Request) agent.Stream {
	ch := make(chan agent.Event)
	close(ch)
	errCh := make(chan error, 1)
	close(errCh)
	return agent.Stream{Events: ch, Err: errCh}
}

type okStorage struct{}

func (okStorage) Ping(context.Context) error                   { return nil }
func (okStorage) CountSessions(context.Context) (int64, error) { return 1, nil }

type badStorage struct{}

func (badStorage) Ping(context.Context) error                   { return errors.New("db locked") }
func (badStorage) CountSessions(context.Context) (int64, error) { return 0, errors.New("db locked") }

func testService(t *testing.T, adapters ...agent.AgentStatus) *bridge.Service {
	t.Helper()
	mgr, err := agent.NewManager(2, adapters)
	if err != nil {
		t.Fatal(err)
	}
	return bridge.NewService(mgr, nil, nil, time.Minute, nil, config.Default())
}

func startTestServer(t *testing.T, svc *bridge.Service, storage StorageProbe) (addr string, stop func()) {
	t.Helper()
	cfg := config.OperationsConfig{
		Enabled:       true,
		Listen:        "127.0.0.1:0",
		DashboardPath: "/",
		HealthPath:    "/healthz",
		ReadinessPath: "/readyz",
		MetricsPath:   "/metrics",
	}
	metrics := NewMetricsWithRegisterer(prometheus.NewRegistry())
	metrics.IncRequest("agy", "general", "success")
	metrics.IncStreamEvent("agy", "text")
	metrics.RecordDuration("agy", "general", 0.12)

	var opts []Option
	if storage != nil {
		opts = append(opts, WithStorage(storage))
	}
	srv := New(cfg, svc, metrics, zap.NewNop(), opts...)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Start(ctx) }()

	select {
	case <-srv.Ready():
		addr = srv.BoundAddr()
	case err := <-done:
		cancel()
		t.Fatalf("server failed before ready: %v", err)
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("server did not bind")
	}

	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Error("server did not stop in time")
			}
		})
	}
	t.Cleanup(stop)
	return addr, stop
}

func TestHealthEndpoint(t *testing.T) {
	svc := testService(t, agent.AgentStatus{
		Adapter: &fakeAdapter{name: "agy"},
		Enabled: true,
	})
	addr, _ := startTestServer(t, svc, okStorage{})

	resp, err := http.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("healthz: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("healthz = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok\n" {
		t.Errorf("healthz body = %q", body)
	}
}

func TestDashboardEndpoint(t *testing.T) {
	svc := testService(t, agent.AgentStatus{
		Adapter: &fakeAdapter{name: "agy"},
		Enabled: true,
	})
	addr, _ := startTestServer(t, svc, okStorage{})

	resp, err := http.Get("http://" + addr + "/")
	if err != nil {
		t.Fatalf("dashboard: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dashboard = %d, want 200", resp.StatusCode)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("content type = %q, want text/html", contentType)
	}
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, want := range []string{"AgentBridge Console", "/readyz", "/metrics", "Connected agents"} {
		if !strings.Contains(text, want) {
			t.Fatalf("dashboard missing %q", want)
		}
	}

	postResp, err := http.Post("http://"+addr+"/", "text/plain", strings.NewReader(""))
	if err != nil {
		t.Fatalf("dashboard POST: %v", err)
	}
	defer postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("dashboard POST = %d, want 405", postResp.StatusCode)
	}
}

func TestReadinessReady(t *testing.T) {
	svc := testService(t,
		agent.AgentStatus{Adapter: &fakeAdapter{name: "agy"}, Enabled: true},
		agent.AgentStatus{Adapter: &fakeAdapter{name: "claude", health: errors.New("missing")}, Enabled: false},
	)
	addr, _ := startTestServer(t, svc, okStorage{})

	resp, err := http.Get("http://" + addr + "/readyz")
	if err != nil {
		t.Fatalf("readyz: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("readyz = %d, want 200: %s", resp.StatusCode, body)
	}
	var rr readinessResponse
	if err := json.NewDecoder(resp.Body).Decode(&rr); err != nil {
		t.Fatal(err)
	}
	if rr.Status != "ready" {
		t.Fatalf("status = %q", rr.Status)
	}
}

func TestReadinessUnhealthyEnabledAdapter(t *testing.T) {
	svc := testService(t, agent.AgentStatus{
		Adapter: &fakeAdapter{name: "agy", health: errors.New("binary not found")},
		Enabled: true,
	})
	addr, _ := startTestServer(t, svc, okStorage{})

	resp, err := http.Get("http://" + addr + "/readyz")
	if err != nil {
		t.Fatalf("readyz: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("expected non-200 when enabled adapter is unhealthy")
	}
	var rr readinessResponse
	if err := json.NewDecoder(resp.Body).Decode(&rr); err != nil {
		t.Fatal(err)
	}
	if rr.Status != "not_ready" {
		t.Fatalf("status = %q, want not_ready", rr.Status)
	}
	found := false
	for _, a := range rr.Adapters {
		if a.Name == "agy" && !a.Healthy && a.Error != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected unhealthy agy with error: %+v", rr.Adapters)
	}
}

func TestReadinessStorageFailure(t *testing.T) {
	svc := testService(t, agent.AgentStatus{
		Adapter: &fakeAdapter{name: "agy"},
		Enabled: true,
	})
	addr, _ := startTestServer(t, svc, badStorage{})

	resp, err := http.Get("http://" + addr + "/readyz")
	if err != nil {
		t.Fatalf("readyz: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("expected non-200 when storage ping fails")
	}
	var rr readinessResponse
	if err := json.NewDecoder(resp.Body).Decode(&rr); err != nil {
		t.Fatal(err)
	}
	if rr.Storage != "error" {
		t.Fatalf("storage = %q", rr.Storage)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	svc := testService(t, agent.AgentStatus{
		Adapter: &fakeAdapter{name: "agy"},
		Enabled: true,
	})
	addr, _ := startTestServer(t, svc, okStorage{})
	readyResp, err := http.Get("http://" + addr + "/readyz")
	if err != nil {
		t.Fatalf("readyz before metrics: %v", err)
	}
	readyResp.Body.Close()

	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatalf("metrics: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("metrics = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, name := range []string{
		"agentbridge_active_requests",
		"agentbridge_requests_total",
		"agentbridge_stream_events_total",
		"agentbridge_adapter_health",
		"agentbridge_sessions_total",
		"agentbridge_request_duration_seconds",
	} {
		if !strings.Contains(text, name) {
			t.Errorf("metrics missing %q", name)
		}
	}
	for _, bad := range []string{"prompt=", "workspace=", "session_id="} {
		if strings.Contains(text, bad) {
			t.Errorf("metrics leaked label %q", bad)
		}
	}
	if !strings.Contains(text, `agentbridge_adapter_health{agent="agy"} 1`) {
		t.Error("adapter health metric was not updated by readiness")
	}
	if !strings.Contains(text, "agentbridge_sessions_total 1") {
		t.Error("session total metric was not updated from storage")
	}
}

func TestGracefulShutdown(t *testing.T) {
	svc := testService(t, agent.AgentStatus{
		Adapter: &fakeAdapter{name: "agy"},
		Enabled: true,
	})
	addr, stop := startTestServer(t, svc, okStorage{})

	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial before stop: %v", err)
	}
	conn.Close()

	stop()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err != nil {
			return
		}
		c.Close()
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("port still accepting after shutdown")
}

func TestDrainMakesNotReady(t *testing.T) {
	cfg := config.OperationsConfig{
		Enabled: true, Listen: "127.0.0.1:0",
		DashboardPath: "/", HealthPath: "/healthz", ReadinessPath: "/readyz", MetricsPath: "/metrics",
	}
	metrics := NewMetricsWithRegisterer(prometheus.NewRegistry())
	svc := testService(t, agent.AgentStatus{Adapter: &fakeAdapter{name: "agy"}, Enabled: true})
	srv := New(cfg, svc, metrics, zap.NewNop(), WithStorage(okStorage{}))
	srv.Drain()

	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()
	srv.Mux().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining readyz = %d, want 503", rec.Code)
	}
	var rr readinessResponse
	if err := json.NewDecoder(rec.Body).Decode(&rr); err != nil {
		t.Fatal(err)
	}
	if rr.Status != "draining" {
		t.Fatalf("status = %q", rr.Status)
	}
}

func TestMetricsCounters(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetricsWithRegisterer(reg)

	m.IncRequest("agy", "general", "success")
	m.IncRequest("agy", "general", "error")
	m.IncStreamEvent("agy", "text")
	m.IncStreamEvent("agy", "tool")
	m.RecordDuration("agy", "general", 0.25)
	m.SetAdapterHealth("agy", true)
	m.IncActiveRequests()
	m.SetSessionsTotal(3)

	if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("agy", "general", "success")); got != 1 {
		t.Errorf("success counter = %v", got)
	}
	if got := testutil.ToFloat64(m.requestsTotal.WithLabelValues("agy", "general", "error")); got != 1 {
		t.Errorf("error counter = %v", got)
	}
	if got := testutil.ToFloat64(m.streamEventsTotal.WithLabelValues("agy", "text")); got != 1 {
		t.Errorf("stream text = %v", got)
	}
	if got := testutil.ToFloat64(m.adapterHealth.WithLabelValues("agy")); got != 1 {
		t.Errorf("health = %v", got)
	}
	if got := testutil.ToFloat64(m.activeRequests); got != 1 {
		t.Errorf("active = %v", got)
	}
	if got := testutil.ToFloat64(m.sessionsTotal); got != 3 {
		t.Errorf("sessions = %v", got)
	}

	// Gather and ensure no PII label names.
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		for _, m := range f.Metric {
			for _, lp := range m.Label {
				name := lp.GetName()
				if name == "prompt" || name == "workspace" || name == "session_id" {
					t.Errorf("forbidden label %q", name)
				}
			}
		}
	}
}

func TestMetricsLabelsNoPII(t *testing.T) {
	m := NewMetricsWithRegisterer(prometheus.NewRegistry())
	// Even if a caller mistakenly passes sensitive strings as agent/task_type,
	// labels are only the three fixed dimensions — not free-form payload fields.
	m.IncRequest("agy", "general", "success")
	m.IncStreamEvent("agy", "text")
	m.RecordDuration("agy", "general", 1.5)

	body := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	m.Handler().ServeHTTP(body, req)
	text := body.Body.String()
	for _, bad := range []string{`prompt=`, `workspace=`, `session_id=`} {
		if strings.Contains(text, bad) {
			t.Errorf("found PII label %q in metrics output", bad)
		}
	}
}

func TestNewMetricsUsesIsolatedRegistries(t *testing.T) {
	first := NewMetrics()
	second := NewMetrics()
	first.IncRequest("agy", "general", "success")
	second.IncRequest("agy", "general", "success")
}

func TestStartReturnsListenError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := config.Default().Operations
	cfg.Enabled = true
	cfg.Listen = ln.Addr().String()
	srv := New(cfg, nil, NewMetrics(), zap.NewNop())
	if err := srv.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "operations listen") {
		t.Fatalf("Start error = %v, want listen failure", err)
	}
}
