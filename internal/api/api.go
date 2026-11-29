// Package api 提供 proxyd 自有的 HTTP API 与内嵌 Web 控制台。
// mihomo 的 external-controller 路由不可扩展，因此使用独立监听地址。
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"proxyd/internal/app"
	"proxyd/internal/config"
	"proxyd/internal/processmem"
)

// webDistFS 是前端构建产物的内嵌文件系统。
//
// 为什么放在 internal/api/dist：Go embed 只能嵌入当前 package 目录下的文件，
// 因此 Vite 构建输出直接写入这里，避免运行时依赖外部 web/dist 目录。
//
//go:embed all:dist
var webDistFS embed.FS

// apiIdleTimeout 是 HTTP keep-alive 连接在两个请求之间允许闲置的最长时间。
// 该超时不作用于正在传输的 /api/traffic 流，只回收客户端遗忘的空闲连接及其缓冲区。
const apiIdleTimeout = 2 * time.Minute

// asyncRefreshTimeout 是一次后台全局刷新或测速允许执行的最长时间。
// 与原 API 行为保持一致；超时上下文同时作为服务关闭时取消在途任务的边界。
const asyncRefreshTimeout = 3 * time.Minute

// defaultMaxRequestBodyBytes 是普通管理写接口的默认请求体体积上限（1 MiB）。
// 文件上传与 OpenVPN 配置导入由各自 handler 设置专用限额。
const defaultMaxRequestBodyBytes int64 = 1 << 20

// Server 包装自有 API 与 Web 控制台的 HTTP 服务。
type Server struct {
	addr string
	app  *app.App
	srv  *http.Server
	ln   net.Listener

	triggerMu      sync.Mutex
	triggerWake    chan struct{}
	triggerCancel  context.CancelFunc
	triggerClosed  bool
	pendingRefresh bool
	pendingTest    bool
	runRefresh     func(context.Context, bool) error

	// memoryProbe 读取当前进程的物理内存占用（来自内嵌 mihomo 的同进程数据面）。
	// 为 nil 时使用 processmem.Footprint；测试注入固定值时替换该字段。
	// 这里不用 mihomo `/memory`：它上报 resident_size，在 darwin 上包含 Go 已归还但
	// 仍驻留的空闲页与全机共享的 dyld 缓存页，展示会明显高估真实占用。
	memoryProbe func() (uint64, bool)

	// restartFn 由进程入口注入，负责派生重启子进程；nil 表示当前运行方式不支持 API 重启。
	restartFn func() error
	// restartInFlight 保证重启只触发一次；重启后进程退出，无需复位。
	restartInFlight atomic.Bool
}

// New 创建 API 服务及惰性启动的刷新任务合并器。
//
// 参数：
//   - addr: string，API 监听地址，例如 127.0.0.1:19091；可使用端口 0 由系统分配。
//   - a: *app.App，应用层用例编排器，负责执行刷新、配置变更和只读查询。
//
// 返回值：
//   - *Server：尚未监听网络的服务实例；首次 trigger 时才创建后台 worker。
//
// 错误情况：构造阶段不做监听或外部 I/O，因此不返回错误。a 为 nil 时构造仍可完成，
// 但任何需要应用层的 handler 都无法工作；正常入口必须传入有效 App。
func New(addr string, a *app.App) *Server {
	return &Server{
		addr:        addr,
		app:         a,
		triggerWake: make(chan struct{}, 1),
		runRefresh:  a.Refresh,
	}
}

// SetRestarter 注入进程重启回调，供 POST /api/restart 使用。
//
// 参数：
//   - fn: func() error，由进程入口实现，负责派生执行 restart 的 detached 子进程；
//     传入 nil 或不调用时，重启接口返回 503。
//
// 返回值：无。
//
// 错误情况：无；该 setter 只保存引用，真正的错误延迟到重启请求时由 fn 返回并记日志。
func (s *Server) SetRestarter(fn func() error) {
	s.restartFn = fn
}

// Start 在后台启动 API 与内嵌 Web 控制台监听。
//
// 参数：无；接收者 `s` 已包含监听地址和应用层编排器。
//
// 返回值：
//   - error：监听地址占用、地址非法或底层 `net.Listen` 失败时返回错误；成功时返回 nil。
//
// 错误情况：
//   - 路由注册阶段不做外部 I/O，不会因为 mihomo 未启动而失败；真正的 controller 访问发生在各 handler 内。
//   - `/api/connections` 与 `/api/traffic` 都是对 external-controller 的受控代理，统一由后端附加 secret，
//     这样 Web/CLI 无需持有凭据，也避免并发开发时在多个入口各自复制鉴权逻辑。
func (s *Server) Start() error {
	if !config.IsLoopbackAPIListen(s.addr) && strings.TrimSpace(s.app.Config().APISecret) == "" {
		return fmt.Errorf("非回环 api-listen %q 必须配置 api-secret 以保护管理接口", s.addr)
	}
	mux := http.NewServeMux()
	// 代理域路由，按关注点分散在各 proxy_*.go 的 register 方法中。
	s.registerProxySubscriptionRoutes(mux)
	s.registerProxyNodeRoutes(mux)
	s.registerProxyTailscaleRoutes(mux)
	s.registerProxyTailscaleCompatRoutes(mux)
	s.registerProxyOpenVPNRoutes(mux)
	s.registerProxyRuleRoutes(mux)
	s.registerProxyAdBlockRoutes(mux)
	s.registerProxyGroupRoutes(mux)
	s.registerProxyPortRoutes(mux)
	// 系统与共享路由（system-proxy/tun/dns-preset/update-check/config/restart/autostart/logs/healthz）。
	s.registerSystemRoutes(mux)
	// 外部集成（dashbord）识别版本与能力。
	s.registerMetaRoutes(mux)
	s.registerModuleRoutes(mux)
	s.registerConfigHistoryRoutes(mux)
	s.registerDiagnosticRoutes(mux)
	// mihomo external-controller 受控代理（/api/traffic、/api/connections*）。
	s.registerControllerRoutes(mux)
	// 「远程连接」周边模块路由（/api/remote*）。
	s.registerRemoteRoutes(mux)
	// 「远程桌面」应用模块路由（/api/desktop*）。
	s.registerDesktopRoutes(mux)
	mux.HandleFunc("GET /", s.handleStatic)
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	s.ln = ln
	// Web 终端会话中转需要知道实际监听地址（":0" 等场景只有监听后才确定）。
	s.app.SetRemoteSessionRelayAddr(ln.Addr().String())
	// ReadHeaderTimeout 防止慢速请求头长期占用连接；IdleTimeout 只回收请求间的空闲
	// keep-alive。不能设置全局 WriteTimeout，因为 /api/traffic 是合法的常驻流式响应。
	s.srv = &http.Server{
		Handler:           s.requireManagementAuth(s.guardWriteRequests(mux)),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       apiIdleTimeout,
	}
	go func() { _ = s.srv.Serve(ln) }()
	return nil
}

// requireManagementAuth 在配置了 api-secret 时为整个管理面增加 HTTP Basic 认证。
//
// 参数说明：
//   - next: http.Handler，包含 Web 静态页、healthz、所有 /api/* 与 WebSocket 终端。
//
// 返回值说明：http.Handler；api-secret 为空时原样返回 next，
// 非空时返回要求用户名 proxyd 和配置口令的中间件。
//
// 错误情况：缺少或错误凭据统一返回 401，且不进入下游 handler；
// 用户名和口令均先做 SHA-256 再常量时间比较，避免直接比较泄露口令前缀。
func (s *Server) requireManagementAuth(next http.Handler) http.Handler {
	secret := s.app.Config().APISecret
	if secret == "" {
		return next
	}
	expectedUserHash := sha256.Sum256([]byte("proxyd"))
	expectedSecretHash := sha256.Sum256([]byte(secret))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Web 终端会话中转以会话凭据（而非管理口令）认证，由 handler 自行校验。
		if isRemoteSessionPipeRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		username, password, ok := r.BasicAuth()
		usernameHash := sha256.Sum256([]byte(username))
		passwordHash := sha256.Sum256([]byte(password))
		if !ok || subtle.ConstantTimeCompare(usernameHash[:], expectedUserHash[:]) != 1 ||
			subtle.ConstantTimeCompare(passwordHash[:], expectedSecretHash[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="proxyd management", charset="UTF-8"`)
			http.Error(w, "management authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Addr 返回实际监听地址（Start 传入 ":0" 时用于取回端口）。
func (s *Server) Addr() string {
	if s.ln == nil {
		return s.addr
	}
	return s.ln.Addr().String()
}

// Shutdown 停止接收后台刷新请求，并优雅关闭 HTTP 服务；超时后强制断开连接。
//
// 参数：
//   - ctx: context.Context，限制 HTTP 在途请求完成的等待时间。
//
// 返回值：无；关闭错误不再向上传播，调用方可依赖方法幂等地完成退出清理。
//
// 错误情况：/api/traffic 是常驻 NDJSON 流，浏览器未关闭时 Shutdown 可能等到 ctx
// 超时，此时退化为 Close。后台刷新 worker 会先收到取消信号，但这里不无限等待它，
// 因为应用层事务可能正在等待自身锁；worker 数量固定为一个，不会继续累积资源。
func (s *Server) Shutdown(ctx context.Context) {
	s.stopTriggerWorker()
	if s.srv == nil {
		return
	}
	if err := s.srv.Shutdown(ctx); err != nil {
		_ = s.srv.Close()
	}
}

// handleStatic 提供内嵌 Web 控制台静态资源，并为前端路由返回 index.html。
//
// 参数：
//   - w: http.ResponseWriter，用于写出静态文件、404 或 fallback 页面。
//   - r: *http.Request，读取 URL path 判断是资产、前端路由还是未知 API。
//
// 返回值：无；响应通过 w 写出。
//
// 错误情况：
//   - `/api/*` 未命中显式 API 路由时返回 404，避免把 API 拼写错误伪装成页面。
//   - 静态资源不存在且不是 API 路径时返回 `index.html`，让 SPA 自己处理路由。
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	dist, err := fs.Sub(webDistFS, "dist")
	if err != nil {
		http.Error(w, "web assets unavailable", http.StatusInternalServerError)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		http.NotFound(w, r)
		return
	}

	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "." || name == "" {
		name = "index.html"
	}
	if f, err := dist.Open(name); err == nil {
		_ = f.Close()
		http.FileServer(http.FS(dist)).ServeHTTP(w, r)
		return
	}
	http.ServeFileFS(w, r, dist, "index.html")
}

// trigger 把全局刷新或测速请求提交给单一后台 worker，并合并尚未执行的同类请求。
//
// 参数：
//   - fetch: bool，true 表示拉订阅后测速，false 表示只测试当前节点。
//
// 返回值：无；API 仍立即返回 202，任务结果延续既有行为写入日志与应用状态。
//
// 错误情况：服务已关闭时忽略新任务。正在执行期间，同类突发请求最多保留一个待执行
// 标记；完整刷新与仅测速分别保留，避免把不同用户意图互相覆盖。
func (s *Server) trigger(fetch bool) {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	if s.triggerClosed {
		return
	}
	if s.triggerCancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		s.triggerCancel = cancel
		go s.runTriggerWorker(ctx)
	}
	if fetch {
		s.pendingRefresh = true
	} else {
		s.pendingTest = true
	}
	select {
	case s.triggerWake <- struct{}{}:
	default:
		// 一个唤醒信号足以让 worker 读取 mutex 保护的全部待执行标记；重复信号没有价值。
	}
}

// runTriggerWorker 串行消费合并后的全局刷新与测速任务。
//
// 参数：
//   - ctx: context.Context，服务关闭时取消 worker 和当前应用层任务。
//
// 返回值：无；每个任务独立建立三分钟超时并把失败写入日志。
//
// 错误情况：应用层错误不终止 worker，后续待执行任务仍会继续。关闭导致的 context
// 错误不重复记录，避免正常退出污染日志；panic 延续 Go 默认行为，不在此吞掉程序错误。
func (s *Server) runTriggerWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.triggerWake:
			for {
				fetch, ok := s.takePendingTrigger()
				if !ok {
					break
				}
				taskCtx, cancel := context.WithTimeout(ctx, asyncRefreshTimeout)
				err := s.runRefresh(taskCtx, fetch)
				cancel()
				if err != nil && ctx.Err() == nil {
					log.Printf("[api] trigger(fetch=%v): %v", fetch, err)
				}
			}
		}
	}
}

// takePendingTrigger 原子地取出一个待执行任务，完整刷新优先于仅测速。
//
// 参数：无；待执行状态保存在 Server 内部并由 triggerMu 保护。
//
// 返回值：
//   - bool：任务的 fetch 参数；没有任务时值无意义。
//   - bool：是否成功取得任务。
//
// 错误情况：无。只清除本次取出的一个标记，另一类任务仍会在当前唤醒周期继续执行。
func (s *Server) takePendingTrigger() (bool, bool) {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	if s.pendingRefresh {
		s.pendingRefresh = false
		return true, true
	}
	if s.pendingTest {
		s.pendingTest = false
		return false, true
	}
	return false, false
}

// stopTriggerWorker 禁止新任务、清空未执行任务并取消唯一后台 worker。
//
// 参数：无。
//
// 返回值：无；方法可重复调用，尚未触发过任务时只记录关闭状态。
//
// 错误情况：不等待应用层回调退出，避免回调正等待应用互斥锁时阻塞 HTTP 关闭。取消
// 上下文会尽快终止支持 context 的网络操作，且固定单 worker 保证最多残留一个在途调用。
func (s *Server) stopTriggerWorker() {
	s.triggerMu.Lock()
	if s.triggerClosed {
		s.triggerMu.Unlock()
		return
	}
	s.triggerClosed = true
	s.pendingRefresh = false
	s.pendingTest = false
	cancel := s.triggerCancel
	s.triggerMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// processMemory 返回要注入连接列表响应的物理内存占用（字节）；不可用时返回 0。
//
// 功能说明：
// 数据面 mihomo 以库方式内嵌在同一个进程里，因此这里直接读取本进程的物理内存，
// 不再向 mihomo `/memory` 取数。两者是两个口径：`/memory` 上报 resident_size，
// 在 darwin 上含 Go 已归还但仍驻留的空闲页与全机共享的 dyld 缓存页；本函数走
// processmem，返回与「活动监视器」一致的 phys_footprint。
//
// 参数：无；接收者 `s` 可提供测试注入的 memoryProbe。
//
// 返回值：
//   - uint64：物理内存占用字节数；探测失败时为 0，调用方据此省略该字段。
//
// 错误情况：无；底层 syscall / 文件读取失败只表现为返回 0，不影响连接列表主请求。
func (s *Server) processMemory() uint64 {
	probe := s.memoryProbe
	if probe == nil {
		probe = processmem.Footprint
	}
	used, ok := probe()
	if !ok {
		return 0
	}
	return used
}

func writeJSON(w http.ResponseWriter, v any) {
	writeJSONStatus(w, http.StatusOK, v)
}

// writeJSONStatus 先设置 JSON 响应头再写入状态码并编码正文，避免先 WriteHeader 导致 Content-Type 失效。
func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// guardWriteRequests 为所有非安全方法（POST/PUT/PATCH/DELETE）增加跨站 CSRF 防护与默认请求体上限：
// 1. 拒绝 Sec-Fetch-Site: cross-site 与非同源 Origin（含 null）；
// 2. 拒绝 CORS 简单请求可绕过预检的 text/plain、application/x-www-form-urlencoded，
//    以及非文件上传接口上的 multipart/form-data；
// 3. 为未声明更大专用限额的写接口统一施加 1 MiB 请求体上限，防止 OOM。
func (s *Server) guardWriteRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
				http.Error(w, "cross-site request forbidden", http.StatusForbidden)
				return
			}
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				parsed, err := url.Parse(origin)
				if err != nil || parsed.Host == "" || !strings.EqualFold(parsed.Host, r.Host) {
					http.Error(w, "cross-origin request forbidden", http.StatusForbidden)
					return
				}
			}
			if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
				mediaType, _, err := mime.ParseMediaType(ct)
				if err == nil {
					switch strings.ToLower(mediaType) {
					case "text/plain", "application/x-www-form-urlencoded":
						http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
						return
					case "multipart/form-data":
						if r.URL.Path != "/api/remote/files/upload" {
							http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
							return
						}
					}
				}
			}
			if !hasDedicatedBodyLimit(r.URL.Path) && r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, defaultMaxRequestBodyBytes)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func hasDedicatedBodyLimit(urlPath string) bool {
	switch urlPath {
	case "/api/remote/files/upload", "/api/proxy/openvpn/preview", "/api/proxy/openvpn/setup":
		return true
	default:
		return false
	}
}
