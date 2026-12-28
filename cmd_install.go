package main

import (
	"bty/internal"
	"bufio"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/urfave/cli/v3"
	"go.xrfang.cn/act"
)

//go:embed assets
var assetsFS embed.FS

const (
	sysUnitDir      = "/etc/systemd/system/"
	unitGatewayPath = sysUnitDir + internal.GatewayService
	unitGatewayTpl  = "assets/botany-gateway.service"
	unitAgentTpl    = "assets/botany-agent.service"

	// binBackupSuffix 备份二进制的后缀：install 覆盖前把旧二进制改名到此，作为上一个可运行版本。
	binBackupSuffix = ".old"
)

// runCmd 执行外部命令，捕获 stdout+stderr，失败时把输出作为 error 返回。
func runCmd(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v\n%s", exe, strings.Join(args, " "),
			err, strings.TrimSpace(string(out)))
	}
	return nil
}

// copyBin 把当前可执行文件复制到 dst（0755）。
// 先写同目录的 dst+".new" 再 rename：目标目录项始终指向完整文件，不暴露半成品。
func copyBin(dst string) {
	exe, err := os.Executable()
	act.Assert(err)
	if exe == dst {
		return
	}
	act.Assert(os.MkdirAll(filepath.Dir(dst), 0755))
	var src, out *os.File
	act.Ensure(os.Open(exe)).Scan(&src)
	defer src.Close()
	tmp := dst + ".new"
	act.Ensure(os.Create(tmp)).Scan(&out) // 覆盖可能残留的 .new
	_, err = io.Copy(out, src)
	if err == nil {
		err = out.Chmod(0755)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		act.Assert(err)
	}
	act.Assert(os.Rename(tmp, dst))
}

// sysctlArgs 为用户级服务时给 systemctl 参数补 --user。
func sysctlArgs(userScoped bool, args ...string) []string {
	if !userScoped {
		return args
	}
	return append([]string{"--user"}, args...)
}

// backupBin 覆盖 dst 之前备份已安装的二进制，返回此前是否存在可回滚的旧版本。
// 用 rename 而非 copy：原子、保留 inode 与属主；备份已存在时被原子替换，只留一代。
func backupBin(dst string) bool {
	if _, err := os.Stat(dst); err != nil {
		return false
	}
	act.Assert(os.Rename(dst, dst+binBackupSuffix))
	return true
}

// restoreBin 删除新二进制后把备份改名回 dst。返回错误而不 panic：回滚路径必须走完。
func restoreBin(dst string) error {
	if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(dst+binBackupSuffix, dst)
}

// waitServiceActive 轮询服务状态，确认是否真正进入 active。
// systemctl restart 对 Type=simple 的进程秒崩常仍返回 0，只靠退出码会漏判安装失败。
func waitServiceActive(userScoped bool, unit string, timeout time.Duration) bool {
	args := sysctlArgs(userScoped, "is-active", unit)
	deadline := time.Now().Add(timeout)
	for {
		out, _ := exec.Command("systemctl", args...).CombinedOutput()
		switch strings.TrimSpace(string(out)) {
		case "active":
			// Type=simple 崩溃重启循环中 is-active 会在 active/activating 间抖动：
			// fork 成功即报 active，exec/初始化崩溃后进入 activating（auto-restart）。
			// 因此 active 不能立即采信，静置 2s 后复核仍 active 才算真正启动成功。
			time.Sleep(2 * time.Second)
			out2, _ := exec.Command("systemctl", args...).CombinedOutput()
			if strings.TrimSpace(string(out2)) == "active" {
				return true
			}
		case "failed":
			return false
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// preInstallSchemaCheck 在覆盖二进制前，用当前（即待安装的新版本）可执行文件
// 对目标 workdir 下的实际库做 schema 探测。判据按 target 区分：agent 有动态
// DB 升级（InitTables 启动自愈），纯新增对象放行，仅不可自愈差异（Blocking）
// 阻断；gateway 无动态 DB 升级，任何差异（Changed）都需人工迁移，一律阻断。
// gateway 库文件尚不存在（全新安装）时跳过检查。此时未改动任何文件，无需
// 回滚；提示走迁移流程，避免装完服务因 schema Assert panic 进入崩溃重启循环。
func preInstallSchemaCheck(target, workDir string) error {
	if target == "gateway" {
		if _, err := os.Stat(filepath.Join(workDir, "botany.db")); err != nil {
			// 全新安装：库尚未创建，无需比对
			return nil
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("定位自身失败: %w", err)
	}
	cmd := exec.Command(exe, "--workdir", workDir, "schema", "--json", target)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		// 退出码 1 = 存在差异，解析差异清单给出可读报告
		var probe internal.SchemaProbe
		if json.Unmarshal(stdout.Bytes(), &probe) == nil && probe.Changed() {
			if target == "agent" && !probe.Blocking() {
				// 纯新增对象：启动时 InitTables 会自动补齐，放行安装
				fmt.Fprintf(os.Stderr, "检测到 %d 处纯新增对象（启动时自动补齐），无需迁移：\n", len(probe.Diffs))
				for _, d := range probe.Diffs {
					fmt.Fprintf(os.Stderr, "  - [%s] %s %s: %s\n", d.DB, d.Kind, d.Name, d.Detail)
				}
				return nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "检测到数据库 schema 存在差异（%d 处），已中止安装：", len(probe.Diffs))
			for _, d := range probe.Diffs {
				if target == "agent" && d.SelfHealable {
					continue
				}
				fmt.Fprintf(&b, "\n  - [%s] %s %s: %s", d.DB, d.Kind, d.Name, d.Detail)
			}
			b.WriteString("\n请先完成 schema 迁移（运行 `bty schema` 查看 DDL，或使用应用内升级流程自动迁移）后再安装。")
			return errors.New(b.String())
		}
		return fmt.Errorf("schema 探测发现差异但结果无法解析；stderr: %s", clipStr(stderr.String()))
	}
	if err != nil {
		return fmt.Errorf("schema 探测执行失败: %v；stderr: %s", err, clipStr(stderr.String()))
	}
	return nil
}

// clipStr 截断过长的命令行输出，避免错误信息淹没终端。
func clipStr(s string) string {
	const max = 2048
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// installGuard 守住「二进制已被覆盖」之后的失败：要么标记成功，要么回滚到旧版本。
type installGuard struct {
	binPath    string
	hadBackup  bool
	userScoped bool
	unit       string
	timeout    time.Duration
	done       bool
}

// guardInstall 覆盖二进制前先停服、再备份，返回用于 defer 的回滚守卫。
// 停服容错（服务可能没装过）；先停再改，避免 systemd 在覆盖窗口内拉起正在写的二进制。
func guardInstall(binPath string, userScoped bool, unit string, timeout time.Duration) *installGuard {
	runCmd("systemctl", sysctlArgs(userScoped, "stop", unit)...)
	return &installGuard{
		binPath:    binPath,
		hadBackup:  backupBin(binPath),
		userScoped: userScoped,
		unit:       unit,
		timeout:    timeout,
	}
}

// Succeed 标记安装成功，defer 时不再回滚。
func (g *installGuard) Succeed() { g.done = true }

// Run 供 defer 调用：安装失败或 panic 时回滚，panic 原样抛回 act.Catch。
func (g *installGuard) Run() {
	if g.done {
		return
	}
	if r := recover(); r != nil {
		g.rollback()
		panic(r)
	}
	g.rollback()
}

// rollback 恢复旧二进制并重启服务；全路径不得 panic，否则会盖掉原始错误。
func (g *installGuard) rollback() {
	fmt.Println("[安装失败] 正在回滚到上一版本二进制...")
	if g.hadBackup {
		if err := restoreBin(g.binPath); err != nil {
			fmt.Printf("[回滚] 恢复旧二进制失败：%v\n", err)
			fmt.Printf("[回滚] 请手工执行：mv %s %s 后重启服务\n",
				g.binPath+binBackupSuffix, g.binPath)
		} else {
			fmt.Printf("[回滚] 已恢复旧二进制：%s\n", g.binPath)
		}
	} else {
		fmt.Println("[回滚] 首次安装，无旧版本可回滚，移除新二进制")
		if err := os.Remove(g.binPath); err != nil && !os.IsNotExist(err) {
			fmt.Printf("[回滚] 移除新二进制失败：%v\n", err)
		}
	}
	if err := runCmd("systemctl", sysctlArgs(g.userScoped, "restart", g.unit)...); err != nil {
		fmt.Printf("[回滚] 重启服务失败：%v\n", err)
	} else {
		fmt.Println("[回滚] 服务已重启")
	}
	if waitServiceActive(g.userScoped, g.unit, g.timeout) {
		fmt.Printf("[回滚] 回滚后服务已启动\n")
	} else {
		fmt.Printf("[回滚] 回滚后服务仍未启动，请手工处理\n")
	}
}

// renderUnit 从嵌入模板渲染占位符，原子写盘到 systemd unit 文件。
// agent（用户级）与 gateway（系统级）模板共用的占位符：
//
//	{PORT_ARGS}    显式 --port 时为 " --port <n>"；否则 ""
//	{WORKDIR_ARGS} 总是 " --workdir <abs path>"（cert / db 路径都依赖）
//	{HTTPS_ARGS}   显式 --https 时为 " --https <domain>"（仅 gateway 模式生效）；否则 ""
//
// gateway 模板额外占位符：
//
//	{USER}   目标用户名（作为 --user 参数）
//	{BIN}    bty 所在目录
//	{NAME}   gateway 名称
func renderUnit(mode, domain string, port int, login, workDir, gwName, unitPath, binDir string) {
	var tmpl []byte
	switch mode {
	case "agent":
		act.Ensure(fs.ReadFile(assetsFS, unitAgentTpl)).Scan(&tmpl)
	case "gateway":
		act.Ensure(fs.ReadFile(assetsFS, unitGatewayTpl)).Scan(&tmpl)
	}
	var portArgs, httpsArgs, wdirArgs string
	if port > 0 && port != internal.DefaultPort {
		portArgs = " --port " + strconv.Itoa(port)
	}
	if domain != "" {
		httpsArgs = " --https " + domain
	}
	if workDir != "" {
		wdirArgs = fmt.Sprintf(" --workdir %q", workDir)
	}
	subst := map[string]string{
		"{USER}":         login,
		"{PORT_ARGS}":    portArgs,
		"{WORKDIR_ARGS}": wdirArgs,
		"{HTTPS_ARGS}":   httpsArgs,
		"{NAME}":         gwName,
		"{BIN}":          binDir,
	}
	for k, v := range subst {
		tmpl = bytes.ReplaceAll(tmpl, []byte(k), []byte(v))
	}
	act.Assert(os.WriteFile(unitPath+".wip", tmpl, 0644))
	act.Assert(os.Rename(unitPath+".wip", unitPath))
}

// userInstallCmd 以普通用户身份把 agent 安装为 systemd 用户级服务（无需 sudo）。
func userInstallCmd(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	if !confirm("将以当前用户身份安装 Bot.any Agent，是否继续（如果要安装 Gateway，请以 root 身份执行）？[y/N] ") {
		fmt.Println("已取消")
		return nil
	}
	home, err := os.UserHomeDir()
	act.Assert(err)
	binDir := filepath.Join(home, ".local", "bin")
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	var port int
	var wdir string
	if cmd.IsSet("port") {
		port = cmd.Int("port")
	}
	if wd := strings.TrimSpace(cmd.String("workdir")); wd != "" {
		wdir = wd
	}
	act.Assert(os.MkdirAll(unitDir, 0755))
	binPath := filepath.Join(binDir, "bty")
	// 安装前 schema 探测：新版本与现有库结构不一致时中止（尚未改动任何文件，无需回滚）
	probeWdir := wdir
	if probeWdir == "" {
		probeWdir = filepath.Join(home, ".local", "share", "botany")
	}
	if err := preInstallSchemaCheck("agent", probeWdir); err != nil {
		return err
	}
	g := guardInstall(binPath, true, internal.AgentService, 20*time.Second)
	defer g.Run()
	copyBin(binPath)
	// 安装时机修复沙箱限制，profile attachment 指向安装后的二进制；结果不影响安装流程
	dearmorArgs := []string{"dearmor", "--force"}
	if cmd.IsSet("port") {
		dearmorArgs = append(dearmorArgs, "--port", strconv.Itoa(port))
	}
	if wdir != "" {
		dearmorArgs = append(dearmorArgs, "--workdir", wdir)
	}
	dc := exec.Command(filepath.Join(binDir, "bty"), dearmorArgs...)
	dc.Stdout, dc.Stderr, dc.Stdin = os.Stdout, os.Stderr, os.Stdin
	// 退出码 1 表示执行了沙箱修复（重启后生效），属正常；其余（含 panic）视为失败，
	// 中止安装并回滚，不再吞掉子进程错误。
	if err := dc.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			act.Assert(false, fmt.Sprintf("dearmor 预检失败: %v", err))
		}
		fmt.Println("已执行沙箱修复，服务将以新 profile 重启")
	}
	renderUnit("agent", "", port, "", wdir, "",
		filepath.Join(unitDir, internal.AgentService), binDir)
	act.Assert(runCmd("systemctl", "--user", "daemon-reload"))
	act.Assert(runCmd("systemctl", "--user", "enable", internal.AgentService))
	act.Assert(runCmd("systemctl", "--user", "restart", internal.AgentService))
	act.Assert(waitServiceActive(true, internal.AgentService, 20*time.Second),
		"Agent 服务启动失败（详见 journalctl --user -u "+internal.AgentService+"），将回滚到上一版本二进制")
	g.Succeed()
	fmt.Printf("\nBot.any Agent服务已安装并启动\n\n")
	act.Ensure(ensureLinger())
	fmt.Println("提示：运行 `bty prepare` 可自检运行环境（浏览器、沙箱等）")
	return nil
}

// ensureLinger 确保当前用户的 linger 已开启：用户级服务默认登出即停，
// 开启 linger 后 systemd 开机即拉起 user manager，服务随 default.target 自启。
func ensureLinger() error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	lf := filepath.Join("/var/lib/systemd/linger", u.Username)
	if _, err := os.Stat(lf); err == nil {
		return nil
	}
	fmt.Println("设置当前用户的开机服务自启...")
	cmd := exec.Command("sudo", "loginctl", "enable-linger", u.Username)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Printf("[ERROR] 设置开机自启失败（%s），请手动执行：\n\n", err)
		fmt.Printf("sudo loginctl enable-linger %s\n\n", u.Username)
		return nil
	}
	fmt.Println("成功")
	return nil
}

// userUninstallCmd 卸载用户级 agent 服务与 ~/.local/bin/bty。
func userUninstallCmd(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	home, err := os.UserHomeDir()
	act.Assert(err)
	if !confirm("将要卸载 Bot.any Agent 服务，是否继续？[y/N] ") {
		fmt.Println("已取消")
		return nil
	}
	runCmd("systemctl", "--user", "stop", internal.AgentService) // 忽略错误（服务可能没装过，下同）
	runCmd("systemctl", "--user", "disable", internal.AgentService)
	remove := func(fn string) {
		if e := os.Remove(fn); e != nil && !os.IsNotExist(e) {
			panic(e)
		}
	}
	remove(filepath.Join(home, ".config", "systemd", "user", internal.AgentService))
	remove(filepath.Join(home, ".local", "bin", "bty"))
	remove(filepath.Join(home, ".local", "bin", "bty"+binBackupSuffix))
	act.Assert(runCmd("systemctl", "--user", "daemon-reload"))
	fmt.Println("Bot.any agent 服务已卸载（用户数据未删除）")
	return nil
}

// installCmd 仅处理 gateway（系统级）；agent 安装走用户级，见 userInstallCmd。
func installCmd(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	act.Assert(os.Getuid() == 0, "必须以非root用户加sudo运行：sudo bty install")
	u := getUser(cmd)
	if uid, _ := strconv.Atoi(u.Uid); uid == 0 {
		return errors.New("必须以非root用户加sudo运行：sudo bty install")
	}
	if !confirm("将要安装 Bot.any Gateway，是否继续（如果要安装 Agent，请不要用 root 身份执行）？[y/N] ") {
		fmt.Println("已取消")
		return nil
	}
	var port int
	var wdir, https, gwName string
	if cmd.IsSet("port") {
		port = cmd.Int("port")
	}
	if wd := strings.TrimSpace(cmd.String("workdir")); wd != "" {
		wdir = wd
	} else {
		// gateway 独立 workdir：严禁与 serve（agent）共享 ~/.local/share/botany。
		// 显式写入 unit，避免依赖运行时缺省分支。
		wdir = internal.DefaultGatewayWorkdir
	}
	reader := bufio.NewReader(os.Stdin)
	fmt.Print("请输入 Gateway 名称：")
	line, _ := reader.ReadString('\n')
	gwName = strings.TrimSpace(line)
	for gwName == "" {
		fmt.Print("名称不能为空，请重新输入：")
		line, _ = reader.ReadString('\n')
		gwName = strings.TrimSpace(line)
	}
	fmt.Print("请输入 HTTPS 域名（直接回车则使用 HTTP）：")
	line, _ = reader.ReadString('\n')
	https = strings.TrimSpace(line)
	binDir := filepath.Join(u.HomeDir, ".local", "bin")
	var uid, gid int
	act.Ensure(strconv.Atoi(u.Uid)).Scan(&uid)
	act.Ensure(strconv.Atoi(u.Gid)).Scan(&gid)
	// sudo 安装时可能以 root 创建 ~/.local，属主错误会导致目标用户自升级失败
	act.Assert(os.MkdirAll(binDir, 0755))
	for _, dir := range []string{filepath.Join(u.HomeDir, ".local"), binDir} {
		if st, err := os.Stat(dir); err == nil && int(st.Sys().(*syscall.Stat_t).Uid) != uid {
			act.Assert(os.Chown(dir, uid, gid))
		}
	}
	binPath := filepath.Join(binDir, "bty")
	// 安装前 schema 探测：gateway 库结构不一致时中止（尚未改动任何文件，无需回滚）
	if err := preInstallSchemaCheck("gateway", wdir); err != nil {
		return err
	}
	// 停服 → 备份改名（bty→bty.old）→ 装入新二进制，失败时由 defer 回滚。
	g := guardInstall(binPath, false, internal.GatewayService, 20*time.Second)
	defer g.Run()
	copyBin(binPath)
	if st, err := os.Stat(binPath); err == nil && int(st.Sys().(*syscall.Stat_t).Uid) != uid {
		act.Assert(os.Chown(binPath, uid, gid))
	}
	// 安装时机修复沙箱限制，profile attachment 指向安装后的二进制；结果不影响安装流程
	dc := exec.Command(filepath.Join(binDir, "bty"), "dearmor", "--force")
	dc.Stdout, dc.Stderr, dc.Stdin = os.Stdout, os.Stderr, os.Stdin
	// 退出码 1 表示执行了沙箱修复（重启后生效），属正常；其余（含 panic）视为失败，
	// 中止安装并回滚，不再吞掉子进程错误。
	if err := dc.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			act.Assert(false, fmt.Sprintf("dearmor 预检失败: %v", err))
		}
		fmt.Println("已执行沙箱修复，服务将以新 profile 重启")
	}
	renderUnit("gateway", https, port, u.Username, wdir, gwName, unitGatewayPath, binDir)
	act.Assert(runCmd("systemctl", "enable", internal.GatewayService))
	act.Assert(runCmd("systemctl", "restart", internal.GatewayService))
	act.Assert(waitServiceActive(false, internal.GatewayService, 20*time.Second),
		"Gateway 服务启动失败（详见 journalctl -u "+internal.GatewayService+"），将回滚到上一版本二进制")
	g.Succeed()
	if port == 0 {
		port = internal.DefaultPort
	}
	if https != "" {
		fmt.Printf("\nBot.any Gateway服务已安装并启动（域名：%s，端口：%d）\n\n", https, port)
	} else {
		fmt.Printf("\nBot.any Gateway服务已安装并启动（端口：%d）\n\n", port)
	}
	return nil
}

// uninstallCmd 仅卸载 gateway（系统级）；agent 卸载走用户级，见 userUninstallCmd。
func uninstallCmd(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	if !confirm("将要卸载 Bot.any Gateway 服务，是否继续？[y/N] ") {
		fmt.Println("已取消。")
		return nil
	}
	act.Assert(os.Getuid() == 0, "必须以 root 身份运行: sudo bty uninstall")
	runCmd("systemctl", "stop", internal.GatewayService) // 忽略错误（服务可能没装过，下同）
	runCmd("systemctl", "disable", internal.GatewayService)
	if e := os.Remove(unitGatewayPath); e != nil && !os.IsNotExist(e) {
		panic(e)
	}
	u := getUser(cmd)
	// 二进制装在目标用户 ~/.local/bin，与 agent 共用；agent 还在则不删
	binPath := filepath.Join(u.HomeDir, ".local", "bin", "bty")
	binBak := binPath + binBackupSuffix
	agentUnit := filepath.Join(u.HomeDir, ".config", "systemd", "user", internal.AgentService)
	if _, e := os.Stat(agentUnit); os.IsNotExist(e) {
		if e := os.Remove(binPath); e != nil && !os.IsNotExist(e) {
			panic(e)
		}
		// 安装备份随二进制一并清理；备份不存在不算错误
		if e := os.Remove(binBak); e != nil && !os.IsNotExist(e) {
			panic(e)
		}
	}
	act.Assert(runCmd("systemctl", "daemon-reload"))
	fmt.Println("Bot.any 服务已卸载（用户数据未删除）")
	return nil
}

// installEntry 按运行身份分流：root 安装 Gateway，普通用户安装 Agent。
func installEntry(ctx context.Context, cmd *cli.Command) (err error) {
	if os.Getuid() == 0 {
		return installCmd(ctx, cmd)
	}
	return userInstallCmd(ctx, cmd)
}

// confirm 打印提示并读取 y/N 确认，直接回车视为拒绝。
func confirm(prompt string) bool {
	fmt.Print(prompt)
	var line string
	fmt.Scanln(&line)
	l := strings.ToLower(strings.TrimSpace(line))
	return l == "y" || l == "yes"
}

// uninstallEntry 按运行身份分流：root 卸载 Gateway，普通用户卸载 Agent。
func uninstallEntry(ctx context.Context, cmd *cli.Command) (err error) {
	if os.Getuid() == 0 {
		return uninstallCmd(ctx, cmd)
	}
	return userUninstallCmd(ctx, cmd)
}
