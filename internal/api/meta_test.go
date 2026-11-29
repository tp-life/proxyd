package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"proxyd/internal/app"
	"proxyd/internal/config"
)

// TestMetaAdvertisesCapabilities 验证 /api/meta 经完整路由可达并列出集成依赖的能力。
func TestMetaAdvertisesCapabilities(t *testing.T) {
	dir := t.TempDir()
	a, err := app.New(&config.Config{
		Listen: "127.0.0.1", Mode: "rule", LogLevel: "silent", StateDir: dir,
		Rules:           []string{"MATCH,PROXY"},
		TailscaleCompat: config.TailscaleCompatConfig{DisableDetect: true},
	}, filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Shutdown)
	srv := New("127.0.0.1:0", a)
	rec := httptest.NewRecorder()
	srv.handleMeta(rec, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	var m Meta
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != "proxyd" || m.APIVersion != MetaAPIVersion || !slices.Contains(m.Capabilities, "tailscale-compat") || !slices.Contains(m.Capabilities, "manual-nodes") {
		t.Fatalf("meta = %+v", m)
	}
}
