package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"proxyd/internal/app"
	"proxyd/internal/config"
)

// TestTailscaleCompatAPISaveAndValidate 验证 Web 保存 control-hosts 会规范化、落盘并出现在 overview，
// 非法条目整体拒绝且不改动已有配置。
func TestTailscaleCompatAPISaveAndValidate(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	a, err := app.New(&config.Config{
		Listen:   "127.0.0.1",
		Mode:     "rule",
		LogLevel: "silent",
		StateDir: dir,
		Rules:    []string{"MATCH,PROXY"},
		// 测试环境不调用真实 tailscale CLI。
		TailscaleCompat: config.TailscaleCompatConfig{DisableDetect: true},
	}, cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Shutdown)
	srv := New("127.0.0.1:0", a)

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.handleSetTailscaleCompat(rec, httptest.NewRequest(http.MethodPost, "/api/tailscale-compat", strings.NewReader(body)))
		return rec
	}

	rec := post(`{"enabled":true,"detect_enabled":false,"control_hosts":["https://HS.Example.com:443/"," hs.example.com ","",  "remote.example.org"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("保存失败 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var st app.TailscaleCompatStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	want := []string{"hs.example.com", "remote.example.org"}
	if !st.Enabled || st.DetectEnabled || !slices.Equal(st.ControlHosts, want) {
		t.Fatalf("保存结果异常: %+v", st)
	}
	saved, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "control-hosts:") || !strings.Contains(string(saved), "hs.example.com") {
		t.Fatalf("control-hosts 未落盘:\n%s", saved)
	}
	if got := a.TailscaleCompatStatus().ControlHosts; !slices.Equal(got, want) {
		t.Fatalf("overview 视图未同步: %v", got)
	}

	rec = post(`{"enabled":true,"detect_enabled":false,"control_hosts":["ok.example.com","1.2.3.4","bad host"]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "1.2.3.4") || !strings.Contains(rec.Body.String(), "bad host") {
		t.Fatalf("非法条目应返回 400 并列出: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := a.TailscaleCompatStatus().ControlHosts; !slices.Equal(got, want) {
		t.Fatalf("校验失败不应改动配置: %v", got)
	}
}
