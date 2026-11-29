// Package tscompat 让本机的 Tailscale / Headscale 客户端与 mihomo 的 TUN、fake-ip 共存。
//
// 冲突根源：tailscaled 自己发出的连接带 fwmark，绕过 mihomo TUN 直接走物理网卡；若控制服务器
// 域名被 fake-ip 解析成 198.18.x.x，tailscaled 会把握手发往一个公网上不存在的地址而一直卡住。
// 因此需要：控制服务器域名与 MagicDNS 后缀不发 fake-ip、Tailscale 网段不进 TUN、
// 发往 Tailscale 网段的流量规则直连。
//
// 控制服务器域名因人而异（官方 controlplane.tailscale.com 或任意自建 Headscale 域名），
// MagicDNS 后缀也一样，所以不能写死：官方域名内置，其余来自用户配置与本机 tailscaled 探测。
package tscompat

import (
	"net/url"
	"runtime"
	"slices"
	"strings"
)

// Tailscale 地址段：IPv4 CGNAT 段与 Tailscale ULA 段（Headscale 默认同样使用）。
const (
	CIDR4 = "100.64.0.0/10"
	CIDR6 = "fd7a:115c:a1e0::/48"
	// MagicDNSResolver 是 tailscaled 内置 DNS 的固定地址。
	MagicDNSResolver = "100.100.100.100"
)

// builtinControlDomains 是官方控制面、登录与 DERP 相关域名，任何安装都需要真实解析。
var builtinControlDomains = []string{"tailscale.com", "tailscale.io", "ts.net"}

// Hosts 是生成配置时需要特殊处理的域名集合。
type Hosts struct {
	// ControlHosts 是控制服务器主机名（不含协议与端口），来自用户配置与本机探测。
	ControlHosts []string
	// MagicDNSSuffixes 是 MagicDNS 后缀（如 tailnet.example.com、tail1234.ts.net）。
	MagicDNSSuffixes []string
}

// InUse 判断是否存在用户配置或探测到的 Tailscale 控制服务器 / MagicDNS 后缀。
func (h Hosts) InUse() bool {
	for _, d := range h.ControlHosts {
		if NormalizeHost(d) != "" {
			return true
		}
	}
	for _, d := range h.MagicDNSSuffixes {
		if NormalizeHost(d) != "" {
			return true
		}
	}
	return false
}

// NormalizeHost 把用户输入或探测得到的 URL / 域名规范化为小写主机名。
//
// 参数：raw string，可为 https://hs.example.com:443、hs.example.com、+.hs.example.com 等形式。
//
// 返回值：string，规范化后的主机名；无法识别或是 IP 地址时返回空串（IP 不经过 DNS，无需处理）。
func NormalizeHost(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "+."), "*.")
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		s = u.Hostname()
	} else if h, _, ok := strings.Cut(s, "/"); ok {
		s = h
	}
	if host, port, ok := strings.Cut(s, ":"); ok && port != "" && !strings.Contains(port, ":") {
		s = host
	}
	s = strings.Trim(s, ".")
	if s == "" || strings.ContainsAny(s, " \t,;'\"") || !strings.Contains(s, ".") {
		return ""
	}
	if isIPLiteral(s) {
		return ""
	}
	return s
}

func isIPLiteral(s string) bool {
	if strings.Contains(s, ":") {
		return true
	}
	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

// domainsToBypass 返回需要真实解析的全部域名（去重、保持稳定顺序）。
func (h Hosts) domainsToBypass() []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		if d := NormalizeHost(raw); d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	for _, d := range builtinControlDomains {
		add(d)
	}
	for _, d := range h.ControlHosts {
		add(d)
	}
	for _, d := range h.MagicDNSSuffixes {
		add(d)
	}
	return out
}

// MergeDNS 在 mihomo dns 段上补齐 Tailscale 兼容项，返回新的 map，不修改入参。
//
// 参数：
//   - dns: map[string]any，手写 dns 段或 proxyd 预设生成的 dns 段；nil 表示未启用 DNS，原样返回 nil。
//   - hosts: Hosts，控制服务器与 MagicDNS 后缀。
//
// 行为：
//   - fake-ip 模式且 fake-ip-filter-mode 为默认黑名单时，向 fake-ip-filter 追加 "+.<域名>"，
//     已存在的条目（含用户手写的同名条目）不重复添加。
//   - whitelist / rule 模式下 fake-ip-filter 的含义或语法不同，追加会改变用户语义，因此不动它。
//   - 探测到 MagicDNS 后缀时，在 nameserver-policy 中把 "+.<后缀>" 交给 100.100.100.100，
//     用户已为该键配置的策略优先。
func MergeDNS(dns map[string]any, hosts Hosts) map[string]any {
	if dns == nil {
		return nil
	}
	out := make(map[string]any, len(dns)+2)
	for k, v := range dns {
		out[k] = v
	}

	mode, _ := out["enhanced-mode"].(string)
	filterMode, _ := out["fake-ip-filter-mode"].(string)
	filterMode = strings.ToLower(strings.TrimSpace(filterMode))
	if strings.EqualFold(mode, "fake-ip") && (filterMode == "" || filterMode == "blacklist") {
		existing := toStrings(out["fake-ip-filter"])
		have := map[string]bool{}
		for _, e := range existing {
			have[strings.ToLower(strings.TrimSpace(e))] = true
		}
		merged := append([]string(nil), existing...)
		for _, d := range hosts.domainsToBypass() {
			entry := "+." + d
			if have[entry] || have[d] {
				continue
			}
			have[entry] = true
			merged = append(merged, entry)
		}
		out["fake-ip-filter"] = merged
	}

	var suffixes []string
	for _, s := range hosts.MagicDNSSuffixes {
		if d := NormalizeHost(s); d != "" && !slices.Contains(suffixes, d) {
			suffixes = append(suffixes, d)
		}
	}
	if len(suffixes) > 0 {
		policy := map[string]any{}
		if raw, ok := out["nameserver-policy"].(map[string]any); ok {
			for k, v := range raw {
				policy[k] = v
			}
		}
		for _, s := range suffixes {
			key := "+." + s
			if _, exists := policy[key]; exists {
				continue
			}
			policy[key] = MagicDNSResolver
		}
		out["nameserver-policy"] = policy
	}
	return out
}

// MergeTUNExclude 把 Tailscale 网段追加到 TUN 的 route-exclude-address，返回新的 extra map。
//
// 参数：extra map[string]any，TUNConfig.Extra（可为 nil）。
//
// 返回值：map[string]any，已包含两段 Tailscale 地址的新 map；用户已有条目保留且不重复。
func MergeTUNExclude(extra map[string]any) map[string]any {
	out := make(map[string]any, len(extra)+1)
	for k, v := range extra {
		out[k] = v
	}
	existing := toStrings(out["route-exclude-address"])
	merged := append([]string(nil), existing...)
	for _, cidr := range []string{CIDR4, CIDR6} {
		if !slices.Contains(existing, cidr) {
			merged = append(merged, cidr)
		}
	}
	out["route-exclude-address"] = merged
	return out
}

// DirectRules 返回让 Tailscale 流量直连的规则行。
//
// 参数：tun bool，TUN 开启时额外放行 tailscaled 进程，避免其 UDP 打洞与 DERP 连接被劫持进代理节点。
func DirectRules(tun bool) []string {
	rules := []string{
		"IP-CIDR," + CIDR4 + ",DIRECT,no-resolve",
		"IP-CIDR6," + CIDR6 + ",DIRECT,no-resolve",
	}
	if tun {
		name := "tailscaled"
		if runtime.GOOS == "windows" {
			name = "tailscaled.exe"
		}
		rules = append(rules, "PROCESS-NAME,"+name+",DIRECT")
	}
	return rules
}

func toStrings(v any) []string {
	switch t := v.(type) {
	case []string:
		return append([]string(nil), t...)
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if t != "" {
			return []string{t}
		}
	}
	return nil
}
