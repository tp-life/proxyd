package tscompat

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"https://Remote.Example.com:443": "remote.example.com",
		"https://hs.example.com/":        "hs.example.com",
		"hs.example.com":                 "hs.example.com",
		"+.hs.example.com":               "hs.example.com",
		"hs.example.com.":                "hs.example.com",
		"hs.example.com:8080":            "hs.example.com",
		"1.2.3.4":                        "",
		"https://[2001:db8::1]:443":      "",
		"localhost":                      "",
		"bad host.com":                   "",
		"":                               "",
	}
	for in, want := range cases {
		if got := NormalizeHost(in); got != want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func filterOf(t *testing.T, dns map[string]any) []string {
	t.Helper()
	return toStrings(dns["fake-ip-filter"])
}

func TestMergeDNSFakeIPBlacklist(t *testing.T) {
	in := map[string]any{
		"enhanced-mode":  "fake-ip",
		"fake-ip-filter": []any{"*.lan", "+.remote.example.com"},
	}
	out := MergeDNS(in, Hosts{
		ControlHosts:     []string{"https://remote.example.com", "https://other.example.org:8443"},
		MagicDNSSuffixes: []string{"tailnet.example.com"},
	})
	got := filterOf(t, out)
	want := []string{"*.lan", "+.remote.example.com", "+.tailscale.com", "+.tailscale.io", "+.ts.net", "+.other.example.org", "+.tailnet.example.com"}
	if !slices.Equal(got, want) {
		t.Fatalf("fake-ip-filter = %v, want %v", got, want)
	}
	if p, _ := out["nameserver-policy"].(map[string]any); p["+.tailnet.example.com"] != MagicDNSResolver {
		t.Fatalf("MagicDNS 后缀应交给 %s: %#v", MagicDNSResolver, out["nameserver-policy"])
	}
	// 入参不被修改
	if len(toStrings(in["fake-ip-filter"])) != 2 || in["nameserver-policy"] != nil {
		t.Fatalf("MergeDNS 修改了入参: %#v", in)
	}
}

func TestMergeDNSRespectsUserIntent(t *testing.T) {
	hosts := Hosts{ControlHosts: []string{"hs.example.com"}, MagicDNSSuffixes: []string{"tailnet.example.com"}}

	for _, mode := range []string{"whitelist", "rule"} {
		in := map[string]any{"enhanced-mode": "fake-ip", "fake-ip-filter-mode": mode, "fake-ip-filter": []any{"+.only.example"}}
		if got := filterOf(t, MergeDNS(in, hosts)); !slices.Equal(got, []string{"+.only.example"}) {
			t.Errorf("%s 模式不应改动 fake-ip-filter: %v", mode, got)
		}
	}

	redir := MergeDNS(map[string]any{"enhanced-mode": "redir-host"}, hosts)
	if _, ok := redir["fake-ip-filter"]; ok {
		t.Errorf("redir-host 不需要 fake-ip-filter: %#v", redir)
	}

	custom := MergeDNS(map[string]any{
		"enhanced-mode":     "fake-ip",
		"nameserver-policy": map[string]any{"+.tailnet.example.com": "10.0.0.53"},
	}, hosts)
	if p := custom["nameserver-policy"].(map[string]any); p["+.tailnet.example.com"] != "10.0.0.53" {
		t.Errorf("用户已配置的 nameserver-policy 应优先: %#v", p)
	}

	if MergeDNS(nil, hosts) != nil {
		t.Errorf("未启用 DNS 时应返回 nil")
	}
}

func TestMergeTUNExcludeAndRules(t *testing.T) {
	out := MergeTUNExclude(map[string]any{"route-exclude-address": []any{"192.168.0.0/16", CIDR4}, "strict-route": true})
	got := toStrings(out["route-exclude-address"])
	if !slices.Equal(got, []string{"192.168.0.0/16", CIDR4, CIDR6}) || out["strict-route"] != true {
		t.Fatalf("route-exclude-address 合并异常: %#v", out)
	}
	if r := DirectRules(false); len(r) != 2 || !strings.HasPrefix(r[0], "IP-CIDR,100.64.0.0/10,DIRECT") {
		t.Fatalf("DirectRules(false) = %v", r)
	}
	if r := DirectRules(true); len(r) != 3 || !strings.HasPrefix(r[2], "PROCESS-NAME,tailscaled") {
		t.Fatalf("DirectRules(true) = %v", r)
	}
}

func TestDetect(t *testing.T) {
	d := Detector{Bin: "tailscale", Run: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "debug prefs":
			return []byte(`{"ControlURL":"https://Remote.Example.com","WantRunning":true}`), nil
		case "status --json":
			return []byte(`{"BackendState":"Running","MagicDNSSuffix":"tailnet.example.com","CurrentTailnet":{"MagicDNSSuffix":"tailnet.example.com"}}`), nil
		}
		return nil, errors.New("unexpected")
	}}
	h := d.Detect(context.Background())
	if !slices.Equal(h.ControlHosts, []string{"remote.example.com"}) || !slices.Equal(h.MagicDNSSuffixes, []string{"tailnet.example.com"}) {
		t.Fatalf("Detect = %+v", h)
	}
	if !h.InUse() || (Hosts{}).InUse() {
		t.Fatalf("InUse 判断异常")
	}

	failing := Detector{Bin: "tailscale", Run: func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("tailscaled not running")
	}}
	if h := failing.Detect(context.Background()); h.InUse() {
		t.Fatalf("命令失败时应返回空结果: %+v", h)
	}
}
