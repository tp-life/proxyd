package app

// 代理域：与本机 Tailscale / Headscale 客户端共存（tailscale-compat）的运行时探测。

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"proxyd/internal/config"
	"proxyd/internal/proxy/tscompat"
)

// tsCompatInterval 是复查本机 tailscaled 控制服务器与 MagicDNS 后缀的周期。
//
// 首次执行 `tailscale up --login-server X` 时 X 会先写入 prefs，再因 fake-ip 卡在登录；
// 周期复查发现 X 后热更新 fake-ip-filter，tailscaled 的下一次重试即可解析到真实 IP。
const tsCompatInterval = 15 * time.Second

// tsCompatState 保存最近一次探测结果；只用于生成配置，不落盘。
type tsCompatState struct {
	mu       sync.RWMutex
	detected tscompat.Hosts
	detector tscompat.Detector
}

// applyTailscaleDetected 把最近一次探测结果写入本次生成用的运行配置副本。
//
// 参数：cfg *config.Config，applyConfigLocked 的运行副本；会被就地修改，调用方不得传入 a.cfg。
func (a *App) applyTailscaleDetected(cfg *config.Config) {
	a.tsCompat.mu.RLock()
	d := a.tsCompat.detected
	a.tsCompat.mu.RUnlock()
	cfg.TailscaleCompat.DetectedControlHosts = append([]string(nil), d.ControlHosts...)
	cfg.TailscaleCompat.DetectedMagicDNSSuffixes = append([]string(nil), d.MagicDNSSuffixes...)
}

// tailscaleDetectEnabled 判断当前配置是否允许调用本机 tailscale CLI。
func (a *App) tailscaleDetectEnabled() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	tc := a.cfg.TailscaleCompat
	return !tc.Disabled && !tc.DisableDetect
}

// detectTailscale 执行一次探测并在结果变化时更新状态。
//
// 返回值：bool，探测结果与上次不同时为 true（调用方据此决定是否热更新）。
func (a *App) detectTailscale(ctx context.Context) bool {
	var hosts tscompat.Hosts
	if a.tailscaleDetectEnabled() {
		hosts = a.tsCompat.detector.Detect(ctx)
	}
	a.tsCompat.mu.Lock()
	defer a.tsCompat.mu.Unlock()
	if a.tsCompat.detected.Equal(hosts) {
		return false
	}
	log.Printf("[tailscale-compat] 本机 Tailscale 控制服务器 %v，MagicDNS 后缀 %v", hosts.ControlHosts, hosts.MagicDNSSuffixes)
	a.tsCompat.detected = hosts
	return true
}

// maintainTailscaleCompat 周期复查本机 tailscaled，结果变化时热更新 mihomo 配置。
//
// 参数：ctx context.Context，取消后立即退出。
//
// 错误情况：热更新失败只记录日志，下一轮探测结果未变化时不会重复尝试，等待下一次常规刷新。
func (a *App) maintainTailscaleCompat(ctx context.Context) {
	ticker := time.NewTicker(tsCompatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !a.detectTailscale(ctx) || ctx.Err() != nil {
				continue
			}
			if err := a.Regenerate(); err != nil {
				log.Printf("[tailscale-compat] 热更新失败: %v", err)
			}
		}
	}
}

// TailscaleCompatStatus 是 tailscale-compat 配置与最近一次探测结果的只读视图。
type TailscaleCompatStatus struct {
	Enabled                  bool     `json:"enabled"`
	DetectEnabled            bool     `json:"detect_enabled"`
	ControlHosts             []string `json:"control_hosts"`
	DetectedControlHosts     []string `json:"detected_control_hosts"`
	DetectedMagicDNSSuffixes []string `json:"detected_magicdns_suffixes"`
}

// TailscaleCompatInput 是 Web / API 提交的完整兼容配置。
type TailscaleCompatInput struct {
	Enabled       bool     `json:"enabled"`
	DetectEnabled bool     `json:"detect_enabled"`
	ControlHosts  []string `json:"control_hosts"`
}

// TailscaleCompatStatus 返回当前兼容配置与探测结果；切片均为副本，非 nil。
func (a *App) TailscaleCompatStatus() TailscaleCompatStatus {
	a.mu.RLock()
	tc := a.cfg.TailscaleCompat
	st := TailscaleCompatStatus{
		Enabled:       !tc.Disabled,
		DetectEnabled: !tc.DisableDetect,
		ControlHosts:  append([]string{}, tc.ControlHosts...),
	}
	a.mu.RUnlock()
	a.tsCompat.mu.RLock()
	st.DetectedControlHosts = append([]string{}, a.tsCompat.detected.ControlHosts...)
	st.DetectedMagicDNSSuffixes = append([]string{}, a.tsCompat.detected.MagicDNSSuffixes...)
	a.tsCompat.mu.RUnlock()
	return st
}

// normalizeControlHosts 把用户输入规范化为去重的小写主机名。
//
// 返回值：[]string，保持输入顺序；error，任一条目不是合法域名（含 IP、空白）时返回并列出全部无效条目。
func normalizeControlHosts(raw []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	var invalid []string
	for _, entry := range raw {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		host := tscompat.NormalizeHost(entry)
		if host == "" {
			invalid = append(invalid, entry)
			continue
		}
		if !seen[host] {
			seen[host] = true
			out = append(out, host)
		}
	}
	if len(invalid) > 0 {
		return nil, fmt.Errorf("以下条目不是有效的域名或 URL（IP 地址无需添加）: %s", strings.Join(invalid, ", "))
	}
	return out, nil
}

// SetTailscaleCompat 保存兼容配置并热更新 mihomo。
//
// 参数：in TailscaleCompatInput，完整替换 enabled / detect_enabled / control-hosts。
//
// 返回值：error，条目无效、配置生成/热更新失败或持久化失败时返回；失败时整体回滚。
//
// 说明：自动探测从关闭切换到开启时会先立即探测一次，使本次热更新就包含探测结果；
// 关闭探测则清空已有探测结果。
func (a *App) SetTailscaleCompat(in TailscaleCompatInput) error {
	hosts, err := normalizeControlHosts(in.ControlHosts)
	if err != nil {
		return err
	}
	next := config.TailscaleCompatConfig{Disabled: !in.Enabled, DisableDetect: !in.DetectEnabled, ControlHosts: hosts}
	if len(next.ControlHosts) == 0 {
		next.ControlHosts = nil
	}
	if err := next.Validate(); err != nil {
		return err
	}

	a.refreshing.Lock()
	defer a.refreshing.Unlock()

	a.mu.Lock()
	old := a.cfg.TailscaleCompat.Clone()
	a.cfg.TailscaleCompat = next
	a.mu.Unlock()

	a.detectTailscale(context.Background())

	if err := a.regenerateCurrentLocked(); err != nil {
		return a.rollbackTailscaleCompatLocked(old, err)
	}
	a.mu.Lock()
	err = a.persistLocked()
	a.mu.Unlock()
	if err != nil {
		return a.rollbackTailscaleCompatLocked(old, err)
	}
	return nil
}

// rollbackTailscaleCompatLocked 恢复旧兼容配置与运行态；调用方须持有 refreshing 锁。
func (a *App) rollbackTailscaleCompatLocked(old config.TailscaleCompatConfig, cause error) error {
	a.mu.Lock()
	a.cfg.TailscaleCompat = old
	a.mu.Unlock()
	a.detectTailscale(context.Background())
	if rollbackErr := a.regenerateCurrentLocked(); rollbackErr != nil {
		return errors.Join(cause, fmt.Errorf("恢复旧 Tailscale 兼容配置失败: %w", rollbackErr))
	}
	return cause
}
