package tscompat

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"time"
)

// CommandRunner 执行本机 tailscale CLI 并返回标准输出；测试可替换。
type CommandRunner func(ctx context.Context, bin string, args ...string) ([]byte, error)

func execRunner(ctx context.Context, bin string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, bin, args...).Output()
}

// Detector 通过本机 tailscale CLI 读取当前控制服务器与 MagicDNS 后缀。
type Detector struct {
	// Run 为空时使用 os/exec。
	Run CommandRunner
	// Bin 为空时自动查找 tailscale 可执行文件。
	Bin string
	// Timeout 是单条命令超时，默认 3s。
	Timeout time.Duration
}

// cliCandidates 返回各平台常见的 tailscale CLI 位置（PATH 之外的兜底）。
func cliCandidates() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Applications/Tailscale.app/Contents/MacOS/Tailscale", "/usr/local/bin/tailscale", "/opt/homebrew/bin/tailscale"}
	case "windows":
		return []string{`C:\Program Files\Tailscale\tailscale.exe`}
	default:
		return []string{"/usr/bin/tailscale", "/usr/sbin/tailscale", "/usr/local/bin/tailscale"}
	}
}

func (d Detector) bin() string {
	if d.Bin != "" {
		return d.Bin
	}
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	for _, c := range cliCandidates() {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// Detect 读取本机 tailscaled 的控制服务器主机名与 MagicDNS 后缀。
//
// 参数：ctx context.Context，用于整体取消。
//
// 返回值：Hosts，未安装 tailscale、tailscaled 未运行或命令失败时对应字段为空（不视为错误）。
//
// 说明：`tailscale up --login-server X` 会先把 X 写入 prefs 再尝试登录，所以即使登录正因
// fake-ip 卡住，这里也能读到 X，调用方据此热更新后 tailscaled 的下一次重试即可成功。
func (d Detector) Detect(ctx context.Context) Hosts {
	bin := d.bin()
	if bin == "" {
		return Hosts{}
	}
	run := d.Run
	if run == nil {
		run = execRunner
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	call := func(args ...string) []byte {
		cctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		out, err := run(cctx, bin, args...)
		if err != nil {
			return nil
		}
		return out
	}

	var h Hosts
	var prefs struct {
		ControlURL string `json:"ControlURL"`
	}
	if out := call("debug", "prefs"); out != nil && json.Unmarshal(out, &prefs) == nil {
		if host := NormalizeHost(prefs.ControlURL); host != "" {
			h.ControlHosts = append(h.ControlHosts, host)
		}
	}
	var status struct {
		MagicDNSSuffix string `json:"MagicDNSSuffix"`
		CurrentTailnet *struct {
			MagicDNSSuffix string `json:"MagicDNSSuffix"`
		} `json:"CurrentTailnet"`
	}
	if out := call("status", "--json"); out != nil && json.Unmarshal(out, &status) == nil {
		for _, s := range []string{status.MagicDNSSuffix, currentSuffix(status.CurrentTailnet)} {
			if host := NormalizeHost(s); host != "" && !slices.Contains(h.MagicDNSSuffixes, host) {
				h.MagicDNSSuffixes = append(h.MagicDNSSuffixes, host)
			}
		}
	}
	return h
}

func currentSuffix(t *struct {
	MagicDNSSuffix string `json:"MagicDNSSuffix"`
}) string {
	if t == nil {
		return ""
	}
	return t.MagicDNSSuffix
}

// Equal 判断两次探测结果是否相同（用于决定是否需要热更新）。
func (h Hosts) Equal(o Hosts) bool {
	return slices.Equal(h.ControlHosts, o.ControlHosts) && slices.Equal(h.MagicDNSSuffixes, o.MagicDNSSuffixes)
}
