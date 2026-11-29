package config

// 代理域配置段：订阅、分组、规则源、TUN 等类型及其校验。

import (
	"fmt"
	"strings"
)

// Subscription is one upstream subscription source.
type Subscription struct {
	Name string `yaml:"name" json:"name"`
	URL  string `yaml:"url" json:"url"`
	// Type is "auto" (default, sniff content), "clash" (Clash YAML) or "share" (base64 share links).
	Type string `yaml:"type" json:"type"`
	// Enabled 使用指针区分旧配置缺失字段和用户显式关闭；缺失时保持历史默认启用行为。
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// PortMapping 使用指针区分旧配置缺失字段和用户显式关闭；缺失时保持历史默认参与端口映射。
	PortMapping *bool `yaml:"port-mapping,omitempty" json:"port_mapping,omitempty"`
	// ImportRules 使用指针区分旧配置缺失字段和用户显式开启；缺失时保持历史默认不导入，
	// 因此升级 proxyd 不会改变既有分流行为。开启后该订阅的 proxy-groups/rules/
	// rule-providers 会参与配置生成（见 internal/proxy/subscribe/routing.go）。
	ImportRules *bool `yaml:"import-subscription-rules,omitempty" json:"import_subscription_rules,omitempty"`
}

// IsEnabled 返回该订阅是否参与拉取、合并、健康检测与端口监听生成。
//
// 参数：无；接收者为待判断的订阅值对象。
//
// 返回值：
//   - bool：enabled 未配置时返回 true，显式配置时返回对应值。
//
// 错误情况：无；值对象不存在 nil 接收者场景，字段缺失按向后兼容语义处理。
func (s Subscription) IsEnabled() bool {
	return s.Enabled == nil || *s.Enabled
}

// PortMappingEnabled 返回该订阅的节点是否参与一对一端口监听生成。
//
// 参数：无；接收者为待判断的订阅值对象。
//
// 返回值：
//   - bool：port-mapping 未配置时返回 true，显式配置时返回对应值。
//
// 错误情况：无；该开关只控制 listener 生成，不影响节点参与路由与稳定端口分配。
func (s Subscription) PortMappingEnabled() bool {
	return s.PortMapping == nil || *s.PortMapping
}

// 订阅自带策略组的默认出口策略（config.yaml 的 subscription-group-fallback）。
//
// 背景：机场订阅常把「AI/流媒体/社交」这类策略组的成员只写成 DIRECT（订阅作者留给自己
// 在客户端里手选）。直接导入后，命中这些组的流量会静默直连，用户以为代理没生效。
// 处理方式是把内置 PROXY 组放到这类组的成员首位——mihomo 的 select 组在未设置
// default-selected 时取成员首位，所以未手选时该组跟随主端口默认出口。
const (
	// GroupFallbackAuto 让「没有任何可用代理成员」的订阅策略组默认走内置 PROXY 组，
	// 也就是当前的主端口默认出口（含 AUTO/DIRECT）；用户手动选择出口时以手动值为准。
	GroupFallbackAuto = "auto"
	// GroupFallbackProxy 让所有订阅策略组的默认出口都走内置 PROXY 组，忽略成员列表里
	// 是否存在可用节点（保守但不会漏掉任何分流组）。
	GroupFallbackProxy = "proxy"
	// GroupFallbackOff 完全尊重订阅作者的成员列表，不做任何改写。
	GroupFallbackOff = "off"
)

// ReservedPolicyNames 是 proxyd 生成配置时自带、订阅路由元信息不能占用的策略名。
//
// 这些名字在核心配置里由 proxyd 固定生成（见 internal/proxy/core），订阅同名策略组
// 必须改名，否则 mihomo 会以 "the duplicate name" 拒绝整份配置，订阅的 MATCH 兜底
// 也会被误解成 proxyd 的默认出口组。
var ReservedPolicyNames = []string{"PROXY", "AUTO", "GLOBAL"}

// AdBlockProviderName 是广告拦截注入的 rule-provider 保留键名。
const AdBlockProviderName = "adblock"

// EffectiveGroupFallback 返回生效的订阅策略组兜底策略。
//
// 参数：无；接收者可为 nil。
//
// 返回值：
//   - string：subscription-group-fallback 的生效值；未配置时返回 GroupFallbackAuto。
//
// 错误情况：无；非法值由 Validate 拦截，这里对未知值保守回退到 auto。
func (c *Config) EffectiveGroupFallback() string {
	if c == nil {
		return GroupFallbackAuto
	}
	switch c.SubscriptionGroupFallback {
	case GroupFallbackAuto, GroupFallbackProxy, GroupFallbackOff:
		return c.SubscriptionGroupFallback
	default:
		return GroupFallbackAuto
	}
}

// ImportRulesEnabled 返回该订阅自带的策略组与规则是否参与配置生成。
//
// 参数：无；接收者为待判断的订阅值对象。
//
// 返回值：
//   - bool：import-subscription-rules 未配置时返回 false（保持历史行为），
//     显式配置时返回对应值。
//
// 错误情况：无；该开关只控制路由元信息导入，节点拉取、健康检测与端口映射不受影响。
func (s Subscription) ImportRulesEnabled() bool {
	return s.ImportRules != nil && *s.ImportRules
}

// NodeGroup 把一组节点聚合到一个指定端口。
type NodeGroup struct {
	Name         string   `yaml:"name" json:"name"`
	Port         int      `yaml:"port" json:"port"`
	Type         string   `yaml:"type,omitempty" json:"type,omitempty"`                 // url-test|fallback|load-balance|select；空值迁移为 url-test
	Subscription string   `yaml:"subscription,omitempty" json:"subscription,omitempty"` // 非空时成员跟随该订阅当前可用节点
	Nodes        []string `yaml:"nodes,omitempty" json:"nodes,omitempty"`               // 节点名列表；与当前可用节点取交集
}

// RuleURL 是一个远程规则源（如 gfwlist），内容跟随订阅刷新拉取，
// 只缓存到 state-dir，不持久化进配置文件。
type RuleURL struct {
	Name string `yaml:"name" json:"name"`
	URL  string `yaml:"url" json:"url"`
}

// TUNConfig 描述 mihomo 的 TUN 配置段。
//
// 常用字段使用强类型，便于 proxyd 提供稳定的开关和默认值；Extra 通过 YAML
// inline 保留 mihomo 新版本增加的高级字段，避免一次 Load/Save 丢失用户手写配置。
// AutoRoute 与 AutoDetectInterface 使用指针，是为了区分“用户显式配置 false”与
// “字段缺失需要应用默认值”两种语义。
type TUNConfig struct {
	Enable              bool           `yaml:"enable" json:"enable"`
	Stack               string         `yaml:"stack" json:"stack"`
	DNSHijack           []string       `yaml:"dns-hijack" json:"dns_hijack"`
	AutoRoute           *bool          `yaml:"auto-route" json:"auto_route"`
	AutoDetectInterface *bool          `yaml:"auto-detect-interface" json:"auto_detect_interface"`
	Extra               map[string]any `yaml:",inline" json:"-"`
}

// DefaultTUNConfig 创建一份默认关闭的 TUN 配置。
//
// 参数：无。
//
// 返回值：
//   - TUNConfig：采用 system 协议栈、自动路由、自动识别出口网卡并劫持 IPv4 DNS 的配置。
//
// 错误情况：无；该函数只构造内存值。
func DefaultTUNConfig() TUNConfig {
	autoRoute := true
	autoDetectInterface := true
	return TUNConfig{
		Enable:              false,
		Stack:               "system",
		DNSHijack:           []string{"0.0.0.0:53"},
		AutoRoute:           &autoRoute,
		AutoDetectInterface: &autoDetectInterface,
	}
}

// ApplyDefaults 为缺失的 TUN 字段补齐默认值，同时保留用户显式设置的 false 和高级字段。
//
// 参数：无；接收者为待补默认值的 TUNConfig 指针。
//
// 返回值：无；直接修改接收者。
//
// 错误情况：无；字段合法性由 Validate 统一检查。
func (t *TUNConfig) ApplyDefaults() {
	defaults := DefaultTUNConfig()
	if t.Stack == "" {
		t.Stack = defaults.Stack
	}
	if t.DNSHijack == nil {
		t.DNSHijack = defaults.DNSHijack
	}
	if t.AutoRoute == nil {
		t.AutoRoute = defaults.AutoRoute
	}
	if t.AutoDetectInterface == nil {
		t.AutoDetectInterface = defaults.AutoDetectInterface
	}
}

// Clone 返回可独立修改的 TUN 配置副本，供热更新失败时回滚。
//
// 参数：无；接收者为源 TUNConfig。
//
// 返回值：
//   - TUNConfig：切片、布尔指针和 Extra 嵌套容器均已复制的副本。
//
// 错误情况：无；未知标量按值保留，map 与切片递归复制，确保跨锁快照安全。
func (t TUNConfig) Clone() TUNConfig {
	out := t
	out.DNSHijack = append([]string(nil), t.DNSHijack...)
	if t.AutoRoute != nil {
		value := *t.AutoRoute
		out.AutoRoute = &value
	}
	if t.AutoDetectInterface != nil {
		value := *t.AutoDetectInterface
		out.AutoDetectInterface = &value
	}
	if t.Extra != nil {
		out.Extra = make(map[string]any, len(t.Extra))
		for key, value := range t.Extra {
			out.Extra[key] = cloneConfigValue(value)
		}
	}
	return out
}

// Validate 校验 proxyd 需要理解的 TUN 字段；其余透传字段交由 mihomo 自检。
//
// 参数：无；接收者为待校验的 TUNConfig。
//
// 返回值：
//   - error：stack 非 mihomo 支持值或 dns-hijack 含空条目时返回错误，否则返回 nil。
//
// 错误情况：高级 Extra 字段的类型或组合错误会在 core.Generate 的 mihomo 解析阶段返回。
func (t TUNConfig) Validate() error {
	switch t.Stack {
	case "system", "gvisor", "mixed":
	default:
		return fmt.Errorf("tun.stack %q 无效（system|gvisor|mixed）", t.Stack)
	}
	for i, address := range t.DNSHijack {
		if strings.TrimSpace(address) == "" {
			return fmt.Errorf("tun.dns-hijack[%d] 不能为空", i)
		}
	}
	return nil
}

// DefaultAdBlockRuleURL 是默认的广告拦截规则集地址：Loyalsoldier clash-rules 的
// reject 列表（约 19 万条广告/跟踪域名，domain 行为 + YAML payload 格式），走 jsDelivr
// CDN，避免「下载规则需要先翻墙」的鸡生蛋问题。可在 adblock.rule-url 覆盖；
// 自定义地址必须提供相同格式（domain behavior 的 YAML payload 文本）。
const DefaultAdBlockRuleURL = "https://cdn.jsdelivr.net/gh/Loyalsoldier/clash-rules@release/reject.txt"

// AdBlockConfig 描述广告拦截子功能：开启后生成配置注入 adblock rule-provider
// （mihomo 负责下载/缓存/周期刷新）与 RULE-SET,adblock,REJECT 规则。
type AdBlockConfig struct {
	Enable  bool   `yaml:"enable" json:"enable"`
	RuleURL string `yaml:"rule-url,omitempty" json:"rule_url,omitempty"`
}

// ApplyDefaults 为缺失的广告拦截字段补齐默认值。
//
// 参数：无；接收者为待补默认值的 AdBlockConfig 指针。
//
// 返回值：无；RuleURL 为空时填入 DefaultAdBlockRuleURL，Enable 保持用户显式设置。
//
// 错误情况：无；字段合法性由 Validate 统一检查。
func (a *AdBlockConfig) ApplyDefaults() {
	if a.RuleURL == "" {
		a.RuleURL = DefaultAdBlockRuleURL
	}
}

// Validate 校验广告拦截配置。
//
// 参数：无；接收者为待校验的 AdBlockConfig。
//
// 返回值：
//   - error：开启时 rule-url 缺失或非 http(s) 地址返回错误，否则返回 nil。
//
// 错误情况：规则集内容与格式的正确性由 mihomo 在加载 rule-provider 时兜底。
func (a AdBlockConfig) Validate() error {
	if !a.Enable {
		return nil
	}
	if !strings.HasPrefix(a.RuleURL, "http://") && !strings.HasPrefix(a.RuleURL, "https://") {
		return fmt.Errorf("adblock.rule-url %q 必须是 http(s) URL", a.RuleURL)
	}
	return nil
}

const (
	// DNSPresetOff 禁用 proxyd 生成的 DNS 段，沿用系统 DNS 或用户手写 dns 配置。
	DNSPresetOff = "off"
	// DNSPresetFakeIP 启用 mihomo fake-ip 增强解析，适合 TUN 场景减少 DNS 泄漏。
	DNSPresetFakeIP = "fake-ip"
	// DNSPresetRedirHost 启用 redir-host 增强解析，保留真实 IP 兼容性。
	DNSPresetRedirHost = "redir-host"
)

// DefaultRules 是快捷启动（无配置文件）时使用的默认规则。
var DefaultRules = []string{
	"GEOSITE,private,DIRECT",
	"GEOIP,private,DIRECT,no-resolve",
	"GEOSITE,cn,DIRECT",
	"GEOIP,CN,DIRECT,no-resolve",
	"MATCH,PROXY",
}

// DefaultPortRange 是未指定时的默认节点映射区间。
const DefaultPortRange = "42000-42100"

// DefaultAutoPort 是开启自动选优端口时的建议端口（主端口默认 41999 的前一位）。
const DefaultAutoPort = 41998

const (
	// GroupTypeURLTest 是组内自动测速择优，保持旧版本节点分组行为。
	GroupTypeURLTest = "url-test"
	// GroupTypeFallback 是按成员顺序故障转移的 mihomo 分组类型。
	GroupTypeFallback = "fallback"
	// GroupTypeLoadBalance 是 mihomo 的负载均衡分组类型。
	GroupTypeLoadBalance = "load-balance"
	// GroupTypeSelect 是手动选择出口的 mihomo 分组类型；选中项由 proxyd 持久化到
	// state-dir/group-selected.json，生成配置时写入 mihomo 的 default-selected。
	GroupTypeSelect = "select"
)

// DefaultGeoXUrl 是默认的 geo 数据下载地址：Loyalsoldier 规则仓库（主流数据源），
// 走 jsDelivr 的 gcore 节点，解决 GitHub 直连受限时 geo 文件下载失败的问题。
// 可在配置里用 geox-url 覆盖；用户显式配置时以用户为准。
var DefaultGeoXUrl = map[string]any{
	"geosite": "https://gcore.jsdelivr.net/gh/Loyalsoldier/v2ray-rules-dat@release/geosite.dat",
	"geoip":   "https://gcore.jsdelivr.net/gh/Loyalsoldier/v2ray-rules-dat@release/geoip.dat",
	"mmdb":    "https://gcore.jsdelivr.net/gh/Loyalsoldier/geoip@release/Country.mmdb",
}

// ValidateCustomRule 宽松校验自定义规则：至少 3 段逗号分隔且各段非空
// （如 DOMAIN-SUFFIX,example.com,DIRECT）。语义正确性由 mihomo 解析兜底。
func ValidateCustomRule(rule string) error {
	parts := strings.Split(rule, ",")
	if len(parts) < 3 {
		return fmt.Errorf("规则 %q 格式应为 类型,内容,策略（至少 3 段）", rule)
	}
	for _, p := range parts {
		if strings.TrimSpace(p) == "" {
			return fmt.Errorf("规则 %q 存在空字段", rule)
		}
	}
	return nil
}

// 分组名不能占用的 mihomo 内置/保留策略名。
var reservedGroupNames = map[string]bool{
	"DIRECT": true, "REJECT": true, "PROXY": true, "AUTO": true, "GLOBAL": true,
}

// CheckGroup 校验新增分组：字段合法，且与现有分组不重名/不重复端口。
func (c *Config) CheckGroup(g NodeGroup) error {
	if err := c.checkGroup(g); err != nil {
		return err
	}
	for _, e := range c.Groups {
		if e.Name == g.Name {
			return fmt.Errorf("分组 %q 已存在", g.Name)
		}
		if e.Port == g.Port {
			return fmt.Errorf("端口 %d 已被分组 %q 占用", g.Port, e.Name)
		}
	}
	return nil
}

// checkGroup 校验分组自身字段及与主端口/节点区间/API 端口的冲突。
func (c *Config) checkGroup(g NodeGroup) error {
	if g.Name == "" {
		return fmt.Errorf("分组名不能为空")
	}
	if g.Type == "" {
		g.Type = GroupTypeURLTest
	}
	switch g.Type {
	case GroupTypeURLTest, GroupTypeFallback, GroupTypeLoadBalance, GroupTypeSelect:
	default:
		return fmt.Errorf("分组类型 %q 无效（url-test|fallback|load-balance|select）", g.Type)
	}
	if g.Subscription == "" && len(g.Nodes) == 0 {
		return fmt.Errorf("分组 %q 必须配置 nodes 或 subscription", g.Name)
	}
	if reservedGroupNames[strings.ToUpper(g.Name)] {
		return fmt.Errorf("分组名 %q 是保留策略名", g.Name)
	}
	if g.Port <= 0 || g.Port > 65535 {
		return fmt.Errorf("分组端口 %d 超出 1-65535", g.Port)
	}
	if g.Port >= c.PortRange[0] && g.Port <= c.PortRange[1] {
		return fmt.Errorf("分组端口 %d 与节点映射区间 [%d, %d] 冲突", g.Port, c.PortRange[0], c.PortRange[1])
	}
	if g.Port == c.MixedPort {
		return fmt.Errorf("分组端口 %d 与主端口冲突", g.Port)
	}
	if p := addrPort(c.APIListen); p == g.Port {
		return fmt.Errorf("分组端口 %d 与 api-listen 冲突", g.Port)
	}
	if p := addrPort(c.ExternalController); p == g.Port {
		return fmt.Errorf("分组端口 %d 与 external-controller 冲突", g.Port)
	}
	if c.AutoPort != 0 && g.Port == c.AutoPort {
		return fmt.Errorf("分组端口 %d 与 auto-port 冲突", g.Port)
	}
	if g.Subscription != "" && !c.hasNodeSource(g.Subscription) {
		return fmt.Errorf("分组 %q 引用的订阅 %q 不存在", g.Name, g.Subscription)
	}
	return nil
}

// CheckPortRange 校验节点一对一映射区间与其它本地入口的不变量。
//
// 参数说明：
//   - lo: int，节点映射区间起始端口（包含）。
//   - hi: int，节点映射区间结束端口（包含）。
//
// 返回值说明：error，区间合法且不覆盖任何保留入口时返回 nil。
//
// 错误情况：边界超出 1-65535、起点大于终点，或覆盖 mixed-port、
// auto-port、api-listen、external-controller 或任一分组端口时返回错误。
// 该领域校验同时供启动配置与运行时变更复用，避免两个入口的规则漂移。
func (c *Config) CheckPortRange(lo, hi int) error {
	if lo <= 0 || hi > 65535 || lo > hi {
		return fmt.Errorf("节点映射区间 [%d, %d] 无效", lo, hi)
	}
	if c.MixedPort >= lo && c.MixedPort <= hi {
		return fmt.Errorf("节点映射区间 [%d, %d] 与 mixed-port %d 冲突", lo, hi, c.MixedPort)
	}
	if c.AutoPort != 0 && c.AutoPort >= lo && c.AutoPort <= hi {
		return fmt.Errorf("节点映射区间 [%d, %d] 与 auto-port %d 冲突", lo, hi, c.AutoPort)
	}
	if port := addrPort(c.APIListen); port >= lo && port <= hi {
		return fmt.Errorf("节点映射区间 [%d, %d] 与 api-listen 端口 %d 冲突", lo, hi, port)
	}
	if port := addrPort(c.ExternalController); port >= lo && port <= hi {
		return fmt.Errorf("节点映射区间 [%d, %d] 与 external-controller 端口 %d 冲突", lo, hi, port)
	}
	for _, group := range c.Groups {
		if group.Port >= lo && group.Port <= hi {
			return fmt.Errorf("节点映射区间 [%d, %d] 与分组 %q 端口 %d 冲突", lo, hi, group.Name, group.Port)
		}
	}
	return nil
}

// hasNodeSource 判断分组 subscription 是否引用了已配置的节点来源。
//
// 参数：
//   - name: string，订阅名；特殊值 `manual` 表示手动节点来源。
//
// 返回值：
//   - bool，来源存在返回 true。
//
// 错误情况：无；仅检查内存配置。
func (c *Config) hasNodeSource(name string) bool {
	if name == "manual" && len(c.ManualNodes) > 0 {
		return true
	}
	for _, sub := range c.Subscriptions {
		if sub.Name == name {
			return true
		}
	}
	return false
}

// CheckMixedPort 校验主端口：1-65535，且不得与节点映射区间、api-listen、
// external-controller、auto-port 或任一分组端口冲突。
func (c *Config) CheckMixedPort(port int) error {
	if port <= 0 || port > 65535 {
		return fmt.Errorf("主端口 %d 超出 1-65535", port)
	}
	if port >= c.PortRange[0] && port <= c.PortRange[1] {
		return fmt.Errorf("主端口 %d 与节点映射区间 [%d, %d] 冲突", port, c.PortRange[0], c.PortRange[1])
	}
	if p := addrPort(c.APIListen); p == port {
		return fmt.Errorf("主端口 %d 与 api-listen 冲突", port)
	}
	if p := addrPort(c.ExternalController); p == port {
		return fmt.Errorf("主端口 %d 与 external-controller 冲突", port)
	}
	if c.AutoPort != 0 && port == c.AutoPort {
		return fmt.Errorf("主端口 %d 与 auto-port 冲突", port)
	}
	for _, g := range c.Groups {
		if g.Port == port {
			return fmt.Errorf("主端口 %d 与分组 %q 端口冲突", port, g.Name)
		}
	}
	return nil
}

// CheckAutoPort 校验自动选优端口：0 表示关闭；否则不得与主端口、
// 节点区间、api/external-controller 端口或分组端口冲突。
func (c *Config) CheckAutoPort(port int) error {
	if port == 0 {
		return nil
	}
	if port < 0 || port > 65535 {
		return fmt.Errorf("auto-port %d 超出 1-65535", port)
	}
	if port >= c.PortRange[0] && port <= c.PortRange[1] {
		return fmt.Errorf("auto-port %d 与节点映射区间 [%d, %d] 冲突", port, c.PortRange[0], c.PortRange[1])
	}
	if port == c.MixedPort {
		return fmt.Errorf("auto-port %d 与主端口冲突", port)
	}
	if p := addrPort(c.APIListen); p == port {
		return fmt.Errorf("auto-port %d 与 api-listen 冲突", port)
	}
	if p := addrPort(c.ExternalController); p == port {
		return fmt.Errorf("auto-port %d 与 external-controller 冲突", port)
	}
	for _, g := range c.Groups {
		if g.Port == port {
			return fmt.Errorf("auto-port %d 与分组 %q 端口冲突", port, g.Name)
		}
	}
	return nil
}

// CheckRuleURL 校验新增规则源：name/url 必填且 name 不重复。
func (c *Config) CheckRuleURL(ru RuleURL) error {
	if ru.Name == "" || ru.URL == "" {
		return fmt.Errorf("规则源 name 和 url 均为必填")
	}
	if !strings.HasPrefix(ru.URL, "http://") && !strings.HasPrefix(ru.URL, "https://") {
		return fmt.Errorf("规则源地址必须是 http(s) URL")
	}
	for _, e := range c.RuleURLs {
		if e.Name == ru.Name {
			return fmt.Errorf("规则源 %q 已存在", ru.Name)
		}
	}
	return nil
}

// TailscaleCompatConfig 控制与本机 Tailscale / Headscale 客户端共存的兼容项，默认开启。
//
// 开启时生成配置会：fake-ip 黑名单模式下让官方控制域名、control-hosts 与本机探测到的控制服务器
// 及 MagicDNS 后缀返回真实 IP；MagicDNS 后缀交给 100.100.100.100 解析；TUN 排除 Tailscale 网段；
// 规则前置 Tailscale 网段（以及 TUN 下的 tailscaled 进程）直连。零值即开启，兼容既有配置。
type TailscaleCompatConfig struct {
	// Disabled 为 true 时完全不注入任何兼容项。
	Disabled bool `yaml:"disabled,omitempty" json:"disabled"`
	// ControlHosts 是额外的控制服务器域名（自建 Headscale 等），可写域名或 URL。
	// 本机 tailscaled 当前使用的控制服务器会被自动探测，这里用于探测不到的场景
	// （如 tailscale CLI 不可用，或希望在首次 `tailscale up` 之前就生效）。
	ControlHosts []string `yaml:"control-hosts,omitempty" json:"control_hosts"`
	// DisableDetect 为 true 时不调用本机 tailscale CLI 自动探测。
	DisableDetect bool `yaml:"disable-detect,omitempty" json:"disable_detect"`

	// DetectedControlHosts / DetectedMagicDNSSuffixes 是运行时探测结果，仅用于生成配置，不落盘。
	DetectedControlHosts     []string `yaml:"-" json:"-"`
	DetectedMagicDNSSuffixes []string `yaml:"-" json:"-"`
}

// IsZero 只按会落盘的字段判断零值，使 yaml omitempty 不因运行时探测结果写出空段。
func (t TailscaleCompatConfig) IsZero() bool {
	return !t.Disabled && !t.DisableDetect && len(t.ControlHosts) == 0
}

// Clone 复制兼容配置，切片不与源共享。
func (t TailscaleCompatConfig) Clone() TailscaleCompatConfig {
	out := t
	out.ControlHosts = append([]string(nil), t.ControlHosts...)
	out.DetectedControlHosts = append([]string(nil), t.DetectedControlHosts...)
	out.DetectedMagicDNSSuffixes = append([]string(nil), t.DetectedMagicDNSSuffixes...)
	return out
}

// Validate 检查 control-hosts 条目非空且不含空白或分隔符。
//
// 返回值：error，存在空条目或明显非法字符时返回，否则为 nil。
func (t TailscaleCompatConfig) Validate() error {
	for i, h := range t.ControlHosts {
		h = strings.TrimSpace(h)
		if h == "" {
			return fmt.Errorf("tailscale-compat.control-hosts[%d]: 不能为空", i)
		}
		if strings.ContainsAny(h, " \t,;'\"") {
			return fmt.Errorf("tailscale-compat.control-hosts[%d]: %q 不是合法的域名或 URL", i, h)
		}
	}
	return nil
}
