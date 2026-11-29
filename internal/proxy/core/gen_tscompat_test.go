package core

import (
	"slices"
	"testing"

	"proxyd/internal/config"
)

func anyStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// TestGenerateTailscaleCompat 验证 TUN + fake-ip 下注入的兼容项能通过 mihomo 自检，
// 且控制服务器来自配置与运行时探测而非写死。
func TestGenerateTailscaleCompat(t *testing.T) {
	cfg := fakeConfig()
	cfg.TUN = config.DefaultTUNConfig()
	cfg.TUN.Enable = true
	cfg.DNSPreset = config.DNSPresetFakeIP
	cfg.TailscaleCompat.ControlHosts = []string{"https://hs.configured.example"}
	cfg.TailscaleCompat.DetectedControlHosts = []string{"remote.detected.example"}
	cfg.TailscaleCompat.DetectedMagicDNSSuffixes = []string{"tailnet.detected.example"}

	buf, err := Generate(cfg, nil, nil)
	if err != nil {
		t.Fatalf("Generate 失败（mihomo 应接受兼容项）: %v", err)
	}
	m := parseYAML(t, buf)
	dns, _ := m["dns"].(map[string]any)
	filter := anyStrings(dns["fake-ip-filter"])
	for _, want := range []string{"*.lan", "+.tailscale.com", "+.hs.configured.example", "+.remote.detected.example", "+.tailnet.detected.example"} {
		if !slices.Contains(filter, want) {
			t.Errorf("fake-ip-filter 缺少 %q: %v", want, filter)
		}
	}
	policy, _ := dns["nameserver-policy"].(map[string]any)
	if policy["+.tailnet.detected.example"] != "100.100.100.100" {
		t.Errorf("nameserver-policy = %#v", policy)
	}
	tun, _ := m["tun"].(map[string]any)
	if ex := anyStrings(tun["route-exclude-address"]); !slices.Contains(ex, "100.64.0.0/10") || !slices.Contains(ex, "fd7a:115c:a1e0::/48") {
		t.Errorf("tun.route-exclude-address = %v", ex)
	}
	rules := anyStrings(m["rules"])
	if !slices.Contains(rules, "IP-CIDR,100.64.0.0/10,DIRECT,no-resolve") || !slices.Contains(rules, "PROCESS-NAME,tailscaled,DIRECT") {
		t.Errorf("rules 缺少 Tailscale 直连: %v", rules)
	}
}

// TestGenerateTailscaleCompatHandwrittenDNS 验证手写 dns 段同样补齐控制服务器，且保留用户条目。
func TestGenerateTailscaleCompatHandwrittenDNS(t *testing.T) {
	cfg := fakeConfig()
	cfg.DNS = map[string]any{
		"enable":         true,
		"enhanced-mode":  "fake-ip",
		"fake-ip-range":  "198.18.0.1/16",
		"nameserver":     []any{"223.5.5.5"},
		"fake-ip-filter": []any{"+.mine.example"},
	}
	cfg.TailscaleCompat.DetectedControlHosts = []string{"remote.detected.example"}
	buf, err := Generate(cfg, nil, nil)
	if err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}
	filter := anyStrings(parseYAML(t, buf)["dns"].(map[string]any)["fake-ip-filter"])
	if filter[0] != "+.mine.example" || !slices.Contains(filter, "+.remote.detected.example") {
		t.Errorf("手写 fake-ip-filter 合并异常: %v", filter)
	}
	if !slices.Contains(anyStrings(cfg.DNS["fake-ip-filter"]), "+.mine.example") || len(anyStrings(cfg.DNS["fake-ip-filter"])) != 1 {
		t.Errorf("生成过程不应修改 cfg.DNS: %#v", cfg.DNS)
	}
}

// TestGenerateTailscaleCompatDisabled 验证关闭兼容项后不注入任何内容。
func TestGenerateTailscaleCompatDisabled(t *testing.T) {
	cfg := fakeConfig()
	cfg.TUN = config.DefaultTUNConfig()
	cfg.TUN.Enable = true
	cfg.DNSPreset = config.DNSPresetFakeIP
	cfg.TailscaleCompat.Disabled = true
	cfg.TailscaleCompat.DetectedControlHosts = []string{"remote.detected.example"}
	buf, err := Generate(cfg, nil, nil)
	if err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}
	m := parseYAML(t, buf)
	if f := anyStrings(m["dns"].(map[string]any)["fake-ip-filter"]); !slices.Equal(f, []string{"*.lan", "*.local", "localhost"}) {
		t.Errorf("关闭后 fake-ip-filter 应为预设原值: %v", f)
	}
	if _, ok := m["tun"].(map[string]any)["route-exclude-address"]; ok {
		t.Errorf("关闭后不应注入 route-exclude-address")
	}
	if slices.Contains(anyStrings(m["rules"]), "IP-CIDR,100.64.0.0/10,DIRECT,no-resolve") {
		t.Errorf("关闭后不应注入 Tailscale 规则")
	}
}
