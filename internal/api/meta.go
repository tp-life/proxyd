package api

// 元信息：供 dashbord 等外部集成识别 proxyd 版本与可用能力，避免两边版本不一致时误调接口。

import (
	"net/http"
)

// MetaAPIVersion 是集成接口契约版本；不兼容变更（删除字段、改语义）时递增。
const MetaAPIVersion = 1

// metaCapabilities 列出外部集成可依赖的接口能力。新增能力只追加，不重命名。
var metaCapabilities = []string{
	"overview",         // GET /api/overview
	"traffic-stream",   // GET /api/traffic（NDJSON）
	"mode",             // POST /api/mode
	"tun",              // POST /api/tun
	"system-proxy",     // POST /api/system-proxy
	"dns-preset",       // POST /api/dns-preset
	"group-select",     // POST /api/groups/{name}/select
	"manual-nodes",     // GET/POST/DELETE /api/manual-nodes
	"tailscale-compat", // GET/POST /api/tailscale-compat
	"test",             // POST /api/test
}

// Meta 是 GET /api/meta 的响应。
type Meta struct {
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	APIVersion   int      `json:"api_version"`
	Capabilities []string `json:"capabilities"`
}

func (s *Server) registerMetaRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/meta", s.handleMeta)
}

// handleMeta 返回版本与能力列表；只读、无副作用，与其它管理接口一样受 api-secret 保护。
func (s *Server) handleMeta(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, Meta{
		Name:         "proxyd",
		Version:      s.app.VersionStatus().Current,
		APIVersion:   MetaAPIVersion,
		Capabilities: append([]string(nil), metaCapabilities...),
	})
}
