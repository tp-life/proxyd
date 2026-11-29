/** 代理设置页仅管理 proxy 上下文的入口、解析与网络接管。 */
import { useEffect, useRef, useState } from "react";
import { ArrowRightLeft } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { Switch as UISwitch } from "@/components/ui/switch";
import { Field } from "@/components/Field";
import { FixedNodeDialog } from "@/components/FixedNodeDialog";
import { PageHeader } from "@/components/PageHeader";
import { SettingTitle } from "@/components/SettingTitle";
import { SettingsJump } from "@/components/SettingsJump";
import { classNames, formatDelay } from "@/lib/format";

/** 代理帮助说明与所属设置一同维护，避免公共页面混入业务规则。 */
const SETTINGS_HELP = {
  mainEntry: {
    heading: "主代理入口如何工作",
    paragraphs: [
      "主端口是应用最常使用的 HTTP + SOCKS5 混合代理入口，按当前的规则、全局或直连模式决定出口。",
      "规则模式下未命中任何规则的流量、以及 TUN 与网关的同类流量，都由「默认出口」决定：可以固定到某个节点，也可以交给 AUTO 测速组自动选择延迟最低的节点，或直接连接（DIRECT）。默认出口只在规则模式生效。",
    ],
    note: "修改端口会热更新代理核心；端口不能与 API、节点映射、自动选优或策略分组端口冲突。",
  },
  nodePorts: {
    heading: "节点端口范围有什么作用",
    paragraphs: [
      "启用后，每个健康节点都会获得一个独立的本地 HTTP + SOCKS5 混合端口。连接某个端口即可固定从对应节点出站，适合多账号、爬虫或需要明确出口的任务。",
      "端口分配会持久化，同一节点在刷新和重启后会尽量沿用原端口。关闭开关只停止这些 listener，不会删除稳定分配，也不影响主端口、自动选优入口或策略分组。",
    ],
    note: "范围容量不足时只会为部分健康节点提供监听；起止端口还必须避开所有其他本机入口。",
  },
  autoPort: {
    heading: "自动选优入口有什么作用",
    paragraphs: [
      "这是一个独立于主端口的快捷入口，始终由 URL-Test 组选择当前延迟最低的健康节点，并绕过访问规则。",
      "它适合希望自动选择低延迟出口、但又不想改变主端口规则行为的应用。填写 0 会关闭此入口，主端口和节点映射不受影响。",
    ],
    note: "没有健康节点时不会启动该 listener；节点恢复后会在后续刷新中自动恢复。",
  },
  dns: {
    heading: "DNS 模式选择指南",
    paragraphs: [
      "DNS 决定域名如何解析，也影响 TUN 流量能否在解析阶段准确命中域名规则。切换预设会热更新 mihomo，不需要重启 proxyd。",
    ],
    items: [
      "不启用预设：沿用系统或配置文件的解析行为。未配置自定义 DNS 时，TUN 的 DNS 劫持和域名规则可能不完整。",
      "Fake IP：先返回保留网段中的虚拟地址，再由 mihomo 还原域名并选择规则。规则识别最稳定，通常是 TUN 的推荐模式；极少数依赖真实 IP、局域网发现或特殊校验的应用可能需要额外排除。",
      "Redir Host：向应用返回真实解析结果，兼容性更高，但域名还原和规则命中的稳定性通常弱于 Fake IP，也更依赖上游 DNS 质量。",
      "自定义 DNS：只要 YAML 中存在 dns 段，就拥有最高优先级，界面预设会被锁定。需要配置 nameserver、fallback、fake-ip-filter 等高级项时应使用这种方式。",
    ],
    note: "一般建议：仅使用系统代理可先保持关闭；开启 TUN 时优先选择 Fake IP，遇到特定应用兼容问题再改用 Redir Host 或自定义 DNS。",
  },
  takeover: {
    heading: "本机接管方式的区别",
    paragraphs: [
      "系统代理只修改操作系统的 HTTP、HTTPS 和 SOCKS 代理设置，适合浏览器及遵循系统代理的应用；进程退出时 proxyd 会尝试恢复原状态。",
      "TUN 在网络层接管 TCP/UDP 流量，可覆盖不读取系统代理的程序，但需要管理员或网络管理权限。通常选择系统代理或 TUN 其中一种即可，同时开启不会改变规则优先级。",
    ],
    note: "修改接管方式可能短暂影响现有连接；操作前请确认主端口和规则配置可用。",
  },
  tailscale: {
    heading: "Tailscale / Headscale 兼容做了什么",
    paragraphs: [
      "tailscaled 自己的连接会绕过 TUN 直接走物理网卡。如果控制服务器域名被 Fake IP 解析成 198.18.x.x，握手会发往一个不存在的地址，表现为 tailscale up 一直无响应。",
      "开启后：官方域名、下方列表中的域名以及自动探测到的控制服务器与 MagicDNS 后缀，在 Fake IP 下都返回真实 IP；MagicDNS 后缀交给 100.100.100.100 解析；TUN 不接管 Tailscale 网段；Tailscale 网段规则直连。",
      "控制服务器因人而异（官方或任意自建 Headscale），自动探测每 15 秒读取一次本机 tailscaled 的当前设置。本机没有 tailscale 命令、关闭了探测，或希望首次登录前就生效时，在列表中手动添加域名。",
    ],
    note: "手写 dns 段同样会补齐这些例外；fake-ip-filter-mode 为 whitelist 或 rule 时不会改动 fake-ip-filter。",
  },
  lanShare: {
    heading: "局域网共享是什么",
    paragraphs: [
      "默认所有代理入口只监听 127.0.0.1，仅本机应用可用。开启共享后切换为监听 0.0.0.0，同一局域网的设备把代理指向 http://<本机IP>:<端口> 即可共用你的代理出口。",
      "切换通过热更新完成，进程不重启、现有配置不丢失；关闭后恢复为只监听 127.0.0.1。若配置文件中 listen 已手改为指定的网卡地址，开启操作会保留该地址不变。",
    ],
    note: "代理数据面没有访问认证：开启期间同网段任何人都能使用你的代理并消耗订阅流量，请仅在可信网络中开启。",
  },
};

/** parseHostLines 把多行/逗号分隔的输入拆成去空白的条目；text 为 string，返回 string[]。 */
function parseHostLines(text) {
  return text.split(/[\n,]+/).map((line) => line.trim()).filter(Boolean);
}

/**
 * TailscaleCompatSetting 编辑 tailscale-compat：开关、自动探测与额外控制服务器域名。
 * 参数：compat 为 overview.tailscale_compat，onPost 为父组件提交函数；返回 JSX。
 * 错误：域名格式由服务端校验并整体拒绝，失败时保留未保存的输入供修改。
 */
function TailscaleCompatSetting({ compat, onPost }) {
  const saved = compat?.control_hosts || [];
  const savedKey = saved.join("\n");
  const [draft, setDraft] = useState(savedKey);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  useEffect(() => {
    if (!dirty) setDraft(savedKey);
  }, [savedKey, dirty]);

  if (!compat) return null;
  const enabled = compat.enabled;
  const detectEnabled = compat.detect_enabled;
  const detectedHosts = compat.detected_control_hosts || [];
  const detectedSuffixes = compat.detected_magicdns_suffixes || [];
  const draftHosts = parseHostLines(draft).map((h) => h.toLowerCase());

  /** submit 以完整配置提交；hosts 为 string[]，返回 Promise<boolean>。 */
  async function submit(next, message) {
    setSaving(true);
    const ok = await onPost("/api/tailscale-compat", { enabled, detect_enabled: detectEnabled, control_hosts: saved, ...next }, message);
    setSaving(false);
    return ok;
  }

  async function saveHosts() {
    if (await submit({ control_hosts: parseHostLines(draft) }, "Tailscale 控制服务器列表已保存")) setDirty(false);
  }

  function pinDetected(host) {
    setDirty(true);
    setDraft((prev) => (prev.trim() ? `${prev.trimEnd()}\n${host}` : host));
  }

  return (
    <section className="setting-row">
      <SettingTitle title="Tailscale 兼容" detail="让本机 Tailscale / Headscale 客户端与 TUN、Fake IP 共存" help={SETTINGS_HELP.tailscale} />
      <div className="setting-control">
        <div className="switch-stack grid">
          <UISwitch checked={enabled} disabled={saving} label="启用 Tailscale 兼容" onCheckedChange={(value) => submit({ enabled: value }, value ? "Tailscale 兼容已开启" : "Tailscale 兼容已关闭")} />
          <UISwitch checked={detectEnabled} disabled={saving || !enabled} label="自动探测本机 tailscaled" onCheckedChange={(value) => submit({ detect_enabled: value }, value ? "已开启自动探测" : "已关闭自动探测")} />
        </div>
        {enabled && detectEnabled && (
          detectedHosts.length || detectedSuffixes.length ? (
            <div className="grid gap-1.5 text-xs">
              <p className="permission-note ok">已探测到本机 Tailscale 配置，自动生效中</p>
              {detectedHosts.map((host) => (
                <div key={host} className="flex flex-wrap items-center gap-2">
                  <span className="text-muted-foreground">控制服务器</span>
                  <code className="mono-input px-1.5 py-0.5">{host}</code>
                  {!draftHosts.includes(host) && (
                    <Button size="sm" variant="ghost" type="button" onClick={() => pinDetected(host)} title="加入下方列表，tailscaled 未运行或探测不可用时仍生效">
                      固定到列表
                    </Button>
                  )}
                </div>
              ))}
              {detectedSuffixes.map((suffix) => (
                <div key={suffix} className="flex flex-wrap items-center gap-2">
                  <span className="text-muted-foreground">MagicDNS</span>
                  <code className="mono-input px-1.5 py-0.5">{suffix}</code>
                </div>
              ))}
            </div>
          ) : (
            <p className="permission-note warn">未探测到本机 Tailscale（未安装、未运行或尚未设置控制服务器），可在下方手动添加域名</p>
          )
        )}
        <Field label="额外控制服务器域名" hint="每行一个，可填域名或 URL，例如 hs.example.com 或 https://hs.example.com；官方 tailscale.com / ts.net 已内置">
          <textarea
            aria-label="额外控制服务器域名"
            className="mono-input min-h-24 w-full border-2 border-ink bg-card p-2 text-xs"
            disabled={!enabled || saving}
            placeholder={"hs.example.com\nhttps://remote.example.org"}
            value={draft}
            onChange={(event) => {
              setDraft(event.target.value);
              setDirty(true);
            }}
          />
        </Field>
        <div className="flex items-center gap-2">
          <Button className="form-submit" type="button" disabled={!enabled || !dirty || saving} onClick={saveHosts}>保存域名</Button>
          {dirty && (
            <Button type="button" variant="ghost" disabled={saving} onClick={() => { setDraft(savedKey); setDirty(false); }}>放弃修改</Button>
          )}
        </div>
      </div>
    </section>
  );
}

// isLoopbackListen 判断 listen 是否为本机回环地址；空值按默认 127.0.0.1 处理。
function isLoopbackListen(addr) {
  const value = (addr || "").trim().toLowerCase();
  return value === "" || value === "localhost" || value === "::1" || value.startsWith("127.");
}

/** exitChoiceLabel 把默认出口取值转换为提示文案；value 为 string，返回 string，无异常。 */
function exitChoiceLabel(value) {
  if (value === "AUTO") return "自动最快";
  if (value === "DIRECT") return "直连";
  return value;
}

/**
 * ProxySettingsPage 渲染代理配置表单。
 * 参数：forms/overview 为 object，onForm/onPost 为 Function；返回 JSX。
 * 错误：端口与运行约束由已有 API 校验；提交失败由父组件提示，失效的默认出口保留回显。
 */
export function ProxySettingsPage({ forms, overview, onForm, onPost }) {
  const [lanShareConfirm, setLanShareConfirm] = useState(false);
  const [exitPickerOpen, setExitPickerOpen] = useState(false);
  const exitTrigger = useRef(null);
  /*
   * 默认出口来自内置 PROXY 组的持久化选中项（节点名 / AUTO / DIRECT），页面只负责回显，
   * 实际选择交给出口弹窗；节点按名字匹配（与 groupstate 口径一致）。AUTO 需要至少一个
   * 可用节点，生成层才创建 AUTO 组。
   */
  const defaultExit = (overview.groups || []).find((group) => group.name === "PROXY")?.selected || "";
  const exitNode = (overview.nodes || []).find((node) => node.name === defaultExit) || null;
  const canAuto = (overview.nodes || []).some((node) => node.alive && !node.tunnel);
  const exitLabel = defaultExit === "AUTO" ? "自动最快（AUTO）" : defaultExit === "DIRECT" ? "直连（DIRECT）" : defaultExit || "未选择默认出口";
  const exitDetail = defaultExit === "AUTO"
    ? "由 AUTO 测速组选择当前延迟最低的可用节点"
    : defaultExit === "DIRECT"
      ? "不经过任何节点，直接访问目标"
      : exitNode
        ? `${exitNode.subscription === "manual" ? "手动节点" : exitNode.subscription || "未知来源"} · ${exitNode.alive ? formatDelay(exitNode) : "当前不可用"}`
        : defaultExit ? "该出口已不在节点目录中，请重新选择" : "尚未设置默认出口，请选择一个出口";
  // 出口是否仍然可用：DIRECT 恒可用，AUTO 需要有可用节点，节点出口需要在目录中存活。
  const exitReady = defaultExit === "DIRECT" || (defaultExit === "AUTO" ? canAuto : Boolean(exitNode?.alive));

  /** openExitPicker 打开出口弹窗并记录焦点入口；event 为 React.MouseEvent，返回 void，无同步异常。 */
  function openExitPicker(event) {
    exitTrigger.current = event.currentTarget;
    setExitPickerOpen(true);
  }
  return (
    <div className="settings-layout">
      <PageHeader eyebrow="代理" title="代理设置" detail="管理代理入口、节点映射、DNS 和本机网络接管。" />
      <SettingsJump sections={[{ id: "settings-ports", label: "代理入口" }, { id: "settings-network", label: "本机网络" }]} />

      <section className="settings-section" id="settings-ports" aria-labelledby="settings-ports-title">
        <div className="settings-section-heading">
          <span>01</span>
          <div>
            <h2 id="settings-ports-title">代理入口</h2>
            <p>管理主端口、节点端口范围和自动选优入口。</p>
          </div>
        </div>
        <div className="settings-grid">
          <section className="setting-row">
            <SettingTitle title="主代理入口" detail="应用通常只需要配置这个端口" help={SETTINGS_HELP.mainEntry} />
            <div className="setting-control">
              <div className="form-grid settings-form">
                <Field label="主端口"><input type="number" min="1" max="65535" value={forms.mainPort} onChange={(event) => onForm("mainPort", event.target.value)} /></Field>
                <Button className="form-submit" type="button" onClick={() => onPost("/api/main-port", { port: Number.parseInt(forms.mainPort, 10) }, `主端口已更新为 ${forms.mainPort}`)}>保存端口</Button>
              </div>
              <Field label="默认出口" hint="规则模式未命中规则的流量出口；TUN 与网关流量同样经过它">
                <button
                  aria-haspopup="dialog"
                  className="exit-picker-trigger"
                  type="button"
                  onClick={openExitPicker}
                >
                  <span className="exit-picker-trigger-main">
                    <strong>{exitLabel}</strong>
                    <small>{exitDetail}</small>
                  </span>
                  <ArrowRightLeft size={16} aria-hidden="true" />
                </button>
              </Field>
              {defaultExit && !exitReady && <p className="permission-note warn">当前默认出口不可用，请重新选择。</p>}
            </div>
          </section>
          <section className="setting-row">
            <SettingTitle title="节点端口范围" detail="健康节点会依次分配到这个范围内" help={SETTINGS_HELP.nodePorts} />
            <div className="setting-control">
              <UISwitch checked={Boolean(overview.port_mapping_enabled)} label="启用节点一对一端口映射" onCheckedChange={(enabled) => onPost("/api/port-mapping", { enabled }, enabled ? "节点端口映射已开启" : "节点端口映射已关闭")} />
              <div className="form-grid settings-form range-form">
                <Field label="起始端口"><input type="number" min="1" max="65535" value={forms.rangeLo} onChange={(event) => onForm("rangeLo", event.target.value)} /></Field>
                <Field label="结束端口"><input type="number" min="1" max="65535" value={forms.rangeHi} onChange={(event) => onForm("rangeHi", event.target.value)} /></Field>
                <Button className="form-submit" type="button" onClick={() => onPost("/api/port-range", { range: `${forms.rangeLo}-${forms.rangeHi}` }, "端口区间已更新")}>保存范围</Button>
              </div>
              <p className="permission-note ok">关闭后保留稳定分配；主端口、自动选优与分组端口继续工作。</p>
            </div>
          </section>
          <section className="setting-row">
            <SettingTitle title="局域网共享" detail="允许局域网设备使用本机代理" help={SETTINGS_HELP.lanShare} />
            <div className="setting-control">
              <UISwitch
                checked={!isLoopbackListen(overview.listen)}
                label="允许局域网设备使用代理"
                onCheckedChange={(enabled) => enabled ? setLanShareConfirm(true) : onPost("/api/lan-share", { enabled: false }, "局域网共享已关闭")}
              />
              <p className="permission-note warn">开启后所有代理入口监听 0.0.0.0；数据面无认证，请仅在可信网络开启。</p>
            </div>
          </section>
          <section className="setting-row">
            <SettingTitle title="自动选优入口" detail="提供一个始终指向低延迟节点的独立端口" help={SETTINGS_HELP.autoPort} />
            <div className="form-grid settings-form">
              <Field label="端口（0 表示关闭）"><input type="number" min="0" max="65535" value={forms.autoPort} onChange={(event) => onForm("autoPort", event.target.value)} /></Field>
              <Button className="form-submit" type="button" onClick={() => onPost("/api/auto-port", { port: Number.parseInt(forms.autoPort, 10) || 0 }, "自动选优端口已更新")}>保存端口</Button>
            </div>
          </section>
        </div>
      </section>

      <section className="settings-section" id="settings-network" aria-labelledby="settings-network-title">
        <div className="settings-section-heading">
          <span>02</span>
          <div>
            <h2 id="settings-network-title">本机网络</h2>
            <p>配置代理 DNS、Tailscale 兼容、系统代理与 TUN。</p>
          </div>
        </div>
        <div className="settings-grid">
          <section className="setting-row">
            <SettingTitle title="DNS 处理" detail="TUN 模式通常与 Fake IP 配合使用" help={SETTINGS_HELP.dns} />
            <div className="setting-control">
              <Field label="DNS 预设">
                <Select
                  ariaLabel="DNS 预设"
                  disabled={overview.dns_custom}
                  value={overview.dns_custom ? "custom" : (overview.dns_preset || "off")}
                  onValueChange={(preset) => onPost("/api/dns-preset", { preset }, `DNS 预设已切换为 ${preset}`)}
                  options={[
                    ...(overview.dns_custom ? [{ value: "custom", label: "使用配置文件中的自定义 DNS" }] : []),
                    { value: "off", label: "不启用 DNS 预设" },
                    { value: "fake-ip", label: "Fake IP" },
                    { value: "redir-host", label: "Redir Host" },
                  ]}
                />
              </Field>
              {overview.dns_custom && <p className="permission-note ok">配置文件中的 DNS 段优先生效</p>}
              {!overview.dns_custom && overview.tun?.enabled && overview.dns_preset === "off" && <p className="permission-note warn">TUN 已开启，建议选择 Fake IP</p>}
            </div>
          </section>
          <TailscaleCompatSetting compat={overview.tailscale_compat} onPost={onPost} />
          <section className="setting-row">
            <SettingTitle title="本机接管" detail="这些开关会修改当前设备的网络集成状态" help={SETTINGS_HELP.takeover} />
            <div className="setting-control switch-stack">
              <UISwitch checked={overview.system_proxy} label="接管系统代理" onCheckedChange={(enabled) => onPost("/api/system-proxy", { enabled }, enabled ? "系统代理已开启" : "系统代理已关闭")} />
              <UISwitch checked={Boolean(overview.tun?.enabled)} label="启用 TUN 模式" onCheckedChange={(enabled) => onPost("/api/tun", { enabled }, enabled ? "TUN 已开启" : "TUN 已关闭")} />
              {overview.tun && <p className={classNames("permission-note", overview.tun.allowed && (!overview.tun.enabled || overview.tun.active) ? "ok" : "warn")}>{overview.tun.enabled && !overview.tun.active ? "TUN 配置已开启但实际未生效，请检查日志" : overview.tun.allowed ? `${overview.tun.platform} 权限可用` : overview.tun.permission}</p>}
            </div>
          </section>
        </div>
      </section>

      {exitPickerOpen && (
        <FixedNodeDialog
          canAuto={canAuto}
          currentNode={defaultExit}
          nodes={overview.nodes}
          triggerElement={exitTrigger.current}
          onClose={() => setExitPickerOpen(false)}
          onSelect={(node) => onPost("/api/groups/PROXY/select", { node }, `默认出口已切换为「${exitChoiceLabel(node)}」`)}
        />
      )}

      <ConfirmDialog
        open={lanShareConfirm}
        onOpenChange={setLanShareConfirm}
        title="开启局域网共享？"
        description="开启后所有代理入口将监听 0.0.0.0，同一局域网的任何设备都能通过 http://<本机IP>:<端口> 使用你的代理。代理数据面没有访问认证，请确认当前网络可信。"
        confirmLabel="开启共享"
        onConfirm={() => onPost("/api/lan-share", { enabled: true }, "局域网共享已开启")}
      />
    </div>
  );
}