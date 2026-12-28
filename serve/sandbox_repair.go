package serve

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/urfave/cli/v3"
	"go.xrfang.cn/sandbox"
)

// sandboxProbeResult 缓存启动探测结果，避免每次请求都 fork 探测子进程。
type sandboxProbeResult struct {
	mu      sync.Mutex
	done    bool
	blocked bool // 沙箱被 AppArmor userns 限制拦截（可修复）
	failed  bool // 沙箱因其他原因不可用
	errMsg  string
}

var sbxProbe sandboxProbeResult

// probeSandbox 在后台实测沙箱可用性并缓存结果。
func probeSandbox() {
	var c sandbox.Config
	// 探测语义必须与运行时一致：按用户配置的 abi_ver 探测（-1/-2 允许无 Landlock），
	// 否则零值 0（strict）会在不支持 Landlock 的内核上误报。
	c.AbiVer = sandboxAbiVer(cf.DB())
	err := c.Probe()
	sbxProbe.mu.Lock()
	defer sbxProbe.mu.Unlock()
	sbxProbe.done = true
	switch {
	case err == nil:
	case errors.Is(err, sandbox.ErrAppArmorUserNS):
		sbxProbe.blocked = true
		sbxProbe.errMsg = err.Error()
	default:
		sbxProbe.failed = true
		sbxProbe.errMsg = err.Error()
	}
}

// sandboxStatus 返回当前探测缓存（未完成时 pending=true）。
func sandboxStatus() map[string]any {
	sbxProbe.mu.Lock()
	defer sbxProbe.mu.Unlock()
	return map[string]any{
		"pending": !sbxProbe.done,
		"blocked": sbxProbe.blocked,
		"failed":  sbxProbe.failed,
		"message": sbxProbe.errMsg,
	}
}

// profilePath 是 AppArmor profile 的系统安装路径。
const profilePath = "/etc/apparmor.d/bty-sandbox"

// profileInstalled 报告修复是否已生效（profile 文件存在且探测通过）。
func profileInstalled() bool {
	if _, err := os.Stat(profilePath); err != nil {
		return false
	}
	sbxProbe.mu.Lock()
	defer sbxProbe.mu.Unlock()
	return sbxProbe.done && !sbxProbe.blocked && !sbxProbe.failed
}

// apparmorAttachment 读已安装的 bty-sandbox profile，返回其 attachment 路径。
func apparmorAttachment() (string, bool) {
	data, err := os.ReadFile(profilePath)
	if err != nil {
		return "", false
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && f[0] == "profile" && f[1] == "bty-sandbox" {
			return f[2], true
		}
	}
	return "", false
}

// selfExecutable 返回当前二进制的真实路径（解符号链接）。
func selfExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return exe
}

// profileStale 报告已安装 profile 的 attachment 与当前二进制不一致（升级后需重装）；
// profile 不存在或内容无法识别时返回 false。
func profileStale() bool {
	att, ok := apparmorAttachment()
	if !ok {
		return false
	}
	exe := selfExecutable()
	return exe != "" && att != exe
}

// buildProfile 生成 AppArmor profile 内容，attachment 用二进制真实路径。
func buildProfile() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return fmt.Sprintf(`abi <abi/4.0>,
include <tunables/global>

profile bty-sandbox %s flags=(unconfined) {
  userns,

  include if exists <local/bty-sandbox>
}
`, exe), nil
}

// buildRepairScript 生成幂等、自包含的修复脚本（pkexec 环境无 HOME/显示变量，全部绝对路径）。
func buildRepairScript(profileFile string) string {
	return fmt.Sprintf(`#!/bin/sh
set -e
install -o root -g root -m 644 %s /etc/apparmor.d/bty-sandbox
apparmor_parser -r /etc/apparmor.d/bty-sandbox
`, profileFile)
}

// runPrivileged 按降级链执行提权命令，返回 (是否执行成功, 是否已尝试, 错误)。
func runPrivileged(script string) (bool, error) {
	// 首选 pkexec：认证框由系统 polkit agent 弹出，密码不经 bty
	if _, err := exec.LookPath("pkexec"); err == nil {
		cmd := exec.Command("pkexec", "/bin/sh", script)
		if err := cmd.Run(); err == nil {
			return true, nil
		}
	}
	// 次选 sudo -A + askpass 助手（zenity/kdialog），密码由 askpass 子进程交给 sudo
	if _, err := exec.LookPath("sudo"); err == nil {
		for _, helper := range []string{"zenity", "kdialog"} {
			if _, err := exec.LookPath(helper); err != nil {
				continue
			}
			askpass := fmt.Sprintf("#!/bin/sh\nexec %s --password 'bty 需要管理员权限安装沙箱配置'\n", helper)
			askFile := filepath.Join(os.TempDir(), fmt.Sprintf("bty-askpass-%d.sh", os.Getpid()))
			if err := os.WriteFile(askFile, []byte(askpass), 0o700); err != nil {
				continue
			}
			defer os.Remove(askFile)
			cmd := exec.Command("sudo", "-A", "/bin/sh", script)
			cmd.Env = append(os.Environ(), "SUDO_ASKPASS="+askFile)
			if err := cmd.Run(); err == nil {
				return true, nil
			}
		}
		// 兜底：无图形环境（服务器）时直接继承终端，由 sudo 自己提示输密码
		cmd := exec.Command("sudo", "/bin/sh", script)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err == nil {
			return true, nil
		}
	}
	return false, errors.New("提权失败（pkexec / sudo 均未成功）")
}

// doRepair 执行修复核心流程：生成 profile 与脚本、提权安装。安装成功即返回，
// 不做原地验证（见函数尾注释）。
// 返回 (是否修复成功, 是否需手动执行, 手动脚本路径, 说明)。
func doRepair() (bool, bool, string, string) {
	profile, err := buildProfile()
	if err != nil {
		return false, false, "", "无法定位 bty 可执行文件: " + err.Error()
	}
	dir, err := os.MkdirTemp("", "bty-repair-")
	if err != nil {
		return false, false, "", "创建临时目录失败: " + err.Error()
	}
	profileFile := filepath.Join(dir, "bty-sandbox-profile")
	scriptFile := filepath.Join(dir, "repair.sh")
	if err := os.WriteFile(profileFile, []byte(profile), 0o644); err != nil {
		return false, false, "", "写入 profile 失败: " + err.Error()
	}
	if err := os.WriteFile(scriptFile, []byte(buildRepairScript(profileFile)), 0o700); err != nil {
		return false, false, "", "写入修复脚本失败: " + err.Error()
	}
	var ok bool
	if os.Getuid() == 0 {
		err = exec.Command("/bin/sh", scriptFile).Run()
		ok = err == nil
	} else {
		ok, err = runPrivileged(scriptFile)
	}
	if !ok {
		// 兜底：脚本自包含且幂等，保留临时目录供手动执行
		return false, true, scriptFile, "自动提权失败，请手动执行: pkexec sh " + scriptFile + " 或 sudo sh " + scriptFile
	}
	defer os.RemoveAll(dir)
	// profile 对当前进程不追溯：userns 在探测子进程 exec 前创建，继承的是本进程
	// （unconfined）的 label，原地重探测必然失败。有效性验证推迟到 reexec 后的启动探测。
	return true, false, "", ""
}

// reexecSelf 原地重启宿主进程：新进程 exec 时按路径挂上 bty-sandbox profile。
func reexecSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}

// Dearmor 是 `bty dearmor` 子命令：探测沙箱，被 AppArmor userns 拦截时修复。
// 退出码 1=执行了修复，0=无需修复/用户拒绝/失败/非交互跳过。
// force 时跳过探测，直接为当前二进制安装 profile（install 场景：
// 子进程会继承父进程 profile 导致探测假阳性，且 attachment 必须指向安装后的路径）；
// 交互环境下安装前仍需用户确认。
func Dearmor(ctx context.Context, cmd *cli.Command) error {
	port := cmd.Int("port")
	wd := cmd.String("workdir")
	if wd == "" {
		u, err := user.Current()
		if err != nil {
			return err
		}
		wd = filepath.Join(u.HomeDir, ".local", "share", "botany")
	}
	force := cmd.Bool("force")
	loadConfig(port, wd)
	probeSandbox()
	sbxProbe.mu.Lock()
	blocked, failed, msg := sbxProbe.blocked, sbxProbe.failed, sbxProbe.errMsg
	sbxProbe.mu.Unlock()
	if !force {
		if failed {
			fmt.Fprintf(os.Stderr, "警告: 沙箱不可用: %s\n", msg)
			return nil
		}
		if !blocked {
			return nil
		}
		fmt.Println("检测到系统限制了非特权用户命名空间（AppArmor userns），沙箱功能不可用。")
		fmt.Println("修复方式：安装 AppArmor profile 白名单（/etc/apparmor.d/bty-sandbox），仅豁免 bty 自身，需要管理员授权。")
	} else {
		// force 仅用于安装流程：attachment 需指向安装后二进制，但探测未拦截且
		// 已有 profile 与当前二进制一致时无需重装（如无 AppArmor 的老系统）。
		if failed {
			fmt.Fprintf(os.Stderr, "警告: 沙箱不可用，跳过 AppArmor profile 安装: %s\n", msg)
			return nil
		}
		if !blocked && !profileStale() {
			return nil
		}
		fmt.Println("正在为当前二进制安装沙箱 AppArmor profile（/etc/apparmor.d/bty-sandbox），需要管理员授权。")
	}
	if stdinIsTerminal() {
		fmt.Print("是否继续? [y/N] ")
		var line string
		fmt.Scanln(&line)
		if l := strings.ToLower(strings.TrimSpace(line)); l != "y" && l != "yes" {
			fmt.Println("已跳过。")
			return nil
		}
	} else if !force {
		fmt.Println("非交互环境，跳过自动修复。可手动执行 `bty dearmor` 完成修复。")
		return nil
	}
	ok, manual, _, rmsg := doRepair()
	if manual {
		fmt.Println(rmsg)
		return nil
	}
	if !ok {
		fmt.Fprintln(os.Stderr, rmsg)
		return nil
	}
	if force {
		fmt.Println("沙箱 profile 已安装。")
		return nil
	}
	// profile 对已运行进程不追溯，退出码 1 通知调用方（serve）重启生效
	fmt.Println("profile 已安装，重启进程使其生效 ...")
	return cli.Exit("", 1)
}

// runDearmor 调用自身 dearmor 子命令探测/修复沙箱；退出码 1 表示执行了修复，原地重启挂上 profile。
func runDearmor(port int, wd string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	args := []string{"dearmor", "--port", strconv.Itoa(port)}
	if wd != "" {
		args = append(args, "--workdir", wd)
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
		return
	}
	if err := reexecSelf(); err != nil {
		fmt.Fprintf(os.Stderr, "自动重启失败: %v，请手动重新运行 bty。\n", err)
	}
}

// stdinIsTerminal 报告标准输入是否为终端设备。
func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
