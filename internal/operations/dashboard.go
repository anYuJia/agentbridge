package operations

import (
	"bytes"
	_ "embed"
	"html/template"
	"net/http"
	"time"
)

type dashboardView struct {
	DashboardPath string
	HealthPath    string
	ReadinessPath string
	MetricsPath   string
	ListenAddr    string
	RenderedAt    string
}

//go:embed dashboard.html
var dashboardHTML string

var dashboardTemplate = template.Must(template.New("dashboard").Parse(dashboardHTML))

func (s *Server) dashboardHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != s.cfg.DashboardPath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var buf bytes.Buffer
	err := dashboardTemplate.Execute(&buf, dashboardView{
		DashboardPath: s.cfg.DashboardPath,
		HealthPath:    s.cfg.HealthPath,
		ReadinessPath: s.cfg.ReadinessPath,
		MetricsPath:   s.cfg.MetricsPath,
		ListenAddr:    s.cfg.Listen,
		RenderedAt:    time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		http.Error(w, "render dashboard", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(buf.Bytes())
}
