package api

// 代理域：与本机 Tailscale / Headscale 客户端共存的兼容配置（tailscale-compat）。

import (
	"encoding/json"
	"net/http"

	"proxyd/internal/app"
)

// registerProxyTailscaleCompatRoutes 登记 tailscale-compat 的查询与保存接口。
func (s *Server) registerProxyTailscaleCompatRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tailscale-compat", s.handleTailscaleCompatStatus)
	mux.HandleFunc("POST /api/tailscale-compat", s.handleSetTailscaleCompat)
}

// handleTailscaleCompatStatus 返回兼容配置与最近一次本机探测结果。
func (s *Server) handleTailscaleCompatStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.app.TailscaleCompatStatus())
}

// handleSetTailscaleCompat 完整替换兼容配置并热更新。
//
// 请求体：`{"enabled":bool,"detect_enabled":bool,"control_hosts":["hs.example.com"]}`。
// 错误情况：JSON 无效、条目不是合法域名或热更新/持久化失败时返回 400，配置保持原样。
func (s *Server) handleSetTailscaleCompat(w http.ResponseWriter, r *http.Request) {
	var req app.TailscaleCompatInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := s.app.SetTailscaleCompat(req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, s.app.TailscaleCompatStatus())
}
