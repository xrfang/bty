package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod/lib/launcher"
	"github.com/urfave/cli/v3"
	"go.xrfang.cn/sandbox"
)

// prepStatus 是 prepare 各步骤的统一状态词。
type prepStatus string

const (
	prepOK       prepStatus = "ok"
	prepMissing  prepStatus = "missing"
	prepBlocked  prepStatus = "blocked"
	prepDegraded prepStatus = "degraded"
	prepSkipped  prepStatus = "skipped"
)

// prepItem 是自检的一步：探测结果 + 是否可自动修复。
type prepItem struct {
	Key     string
	Status  prepStatus
	Detail  string
	FixHint string
	// fix 非 nil 表示 --fix 可处理（返回修复后的说明文字）。
	fix func(ctx context.Context) (string, error)
}

// prepStepKeys 是步骤顺序（也用于 --step 校验）。
var prepStepKeys = []string{
	"sandbox",  // Landlock / userns / 生效模式
	"boundary", // 正负向冒烟：边界是否真的生效
	"ro_paths", // sandbox.ro_paths 配置的路径是否还存在
	"mounts",   // 沙箱挂载清单里的宿主文件是否存在
	"browser",  // 浏览器可用性 / 安装
	"linger",   // systemd 用户 lingering
}

// probePrepSteps 依次探测给定步骤（空=全部）。
func probePrepSteps(ctx context.Context, only string) []prepItem {
	var items []prepItem
	for _, k := range prepStepKeys {
		if only != "" && k != only {
			continue
		}
		items = append(items, probePrepStep(ctx, k))
	}
	return items
}

func probePrepStep(ctx context.Context, key string) prepItem {
	switch key {
	case "sandbox":
		return probePrepSandbox()
	case "boundary":
		return probePrepBoundary(ctx)
	case "ro_paths":
		return probePrepRoPaths()
	case "mounts":
		return probePrepMounts()
	case "browser":
		return probePrepBrowser(ctx)
	case "linger":
		return probePrepLinger()
	}
	return prepItem{Key: key, Status: prepSkipped, Detail: "未知步骤"}
}

// probePrepSandbox 检查沙箱可用性与实际生效的模式（三态：real / 报错 / fake）。
func probePrepSandbox() prepItem {
	it := prepItem{Key: "sandbox"}
	cfg := &sandbox.Config{AbiVer: sandboxAbiVer(cf.DB())}
	err := cfg.Probe()
	switch {
	case errors.Is(err, sandbox.ErrAppArmorUserNS):
		it.Status = prepBlocked
		if att, ok := apparmorAttachment(); ok {
			if exe := selfExecutable(); exe != "" && exe != att {
				it.Detail = fmt.Sprintf("AppArmor profile 绑定的二进制是 %s，当前运行的是 %s", att, exe)
				// 不要建议对当前二进制再跑 dearmor：profile 只有一个名字（bty-sandbox），
				// 重装会把 attachment 改掉，反而弄坏安装后那个正在用的沙箱。
				it.FixHint = fmt.Sprintf("改用 %s 运行 prepare（服务用的就是它）", att)
				return it
			}
		}
		it.Detail = "系统限制了非特权用户命名空间（AppArmor userns），沙箱不可用"
		it.FixHint = "运行 `bty dearmor` 安装 AppArmor profile 白名单（需管理员授权）"
	case err != nil:
		it.Status = prepBlocked
		it.Detail = err.Error()
		it.FixHint = "内核需支持 Landlock；或显式设置 sandbox.abi_ver=-1 接受降级（无隔离，慎用）"
	case cfg.Mode() == sandbox.ModeFake:
		it.Status = prepDegraded
		it.Detail = "fake 模式：无 namespace / mount / landlock，沙箱内 shell 等价于以当前用户直接执行"
		it.FixHint = "把 sandbox.abi_ver 设为 2（要求内核支持 Landlock）；fake 模式下 sandbox.ro_paths 与 /root 映射均不生效"
	default:
		it.Status = prepOK
		it.Detail = fmt.Sprintf("landlock ABI %d，namespace 实测通过", cfg.AbiVerFinal())
	}
	return it
}

// probePrepBoundary 用正负向冒烟验证沙箱边界真的生效：
// 白名单内读取必须成功，白名单外（canary）读取必须失败。
//
// 沙箱内的路径视图：HomeDir 被 bind 到 /root、TempDir 被 bind 到 /tmp，
// 故正向用 /root/... 访问；canary 必须放在既不在 /tmp 也不在 /root 的目录，
// 否则「读不到」只是路径在沙箱视图里不存在，会误判为边界生效。
func probePrepBoundary(ctx context.Context) prepItem {
	it := prepItem{Key: "boundary"}
	abi := sandboxAbiVer(cf.DB())
	if abi < 0 {
		it.Status = prepSkipped
		it.Detail = "fake 模式无边界可验证"
		return it
	}
	// 沙箱本身不可用时不做边界冒烟（否则与 sandbox 步骤重复报错）
	if err := (&sandbox.Config{AbiVer: abi}).Probe(); err != nil {
		it.Status = prepSkipped
		it.Detail = "沙箱不可用，跳过边界验证"
		return it
	}
	canaryBase, err := os.UserCacheDir()
	if err != nil || canaryBase == "" {
		canaryBase = os.Getenv("HOME")
	}
	if canaryBase == "" ||
		canaryBase == "/tmp" || strings.HasPrefix(canaryBase, "/tmp/") ||
		canaryBase == "/root" || strings.HasPrefix(canaryBase, "/root/") {
		it.Status = prepSkipped
		it.Detail = "HOME/cache 位于 /tmp 或 /root，无法构造越界探测（沙箱内 /tmp、/root 被重映射）"
		return it
	}
	if err := os.MkdirAll(canaryBase, 0o700); err != nil {
		it.Status = prepBlocked
		it.Detail = err.Error()
		return it
	}
	home, err := os.MkdirTemp("", "bty-prep-home-")
	if err != nil {
		it.Status = prepBlocked
		it.Detail = err.Error()
		return it
	}
	defer os.RemoveAll(home)
	canaryDir, err := os.MkdirTemp(canaryBase, "bty-prep-canary-")
	if err != nil {
		it.Status = prepBlocked
		it.Detail = err.Error()
		return it
	}
	defer os.RemoveAll(canaryDir)
	if err = os.WriteFile(filepath.Join(home, "ok.txt"), []byte("ok"), 0o644); err != nil {
		it.Status = prepBlocked
		it.Detail = err.Error()
		return it
	}
	canary := filepath.Join(canaryDir, "secret")
	if err = os.WriteFile(canary, []byte("do-not-read"), 0o600); err != nil {
		it.Status = prepBlocked
		it.Detail = err.Error()
		return it
	}

	cfg := &sandbox.Config{
		AbiVer:  abi,
		HomeDir: home,
		TempDir: filepath.Join(home, "tmp"),
	}
	cfg.Network.Bypass = true
	cfg.RwxPaths.Set(home, "/dev/null", "/dev/zero", "/dev/random", "/dev/urandom")
	cfg.RoxPaths.Set("/usr", "/bin", "/lib", "/lib64")
	cfg.Shell = []string{"bash", "-c"}
	if err = os.MkdirAll(cfg.TempDir, 0o755); err != nil {
		it.Status = prepBlocked
		it.Detail = err.Error()
		return it
	}

	var out bytes.Buffer
	cfg.Stdout, cfg.Stderr = &out, &out
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// 正向：白名单内必须读得到（同时证明沙箱本身能跑起来）
	if err := sandbox.RunContext(ctx, cfg, "cat /root/ok.txt"); err != nil {
		it.Status = prepBlocked
		it.Detail = fmt.Sprintf("正向探测失败（沙箱跑不起来）: %v: %s", err, strings.TrimSpace(out.String()))
		return it
	}
	// 负向：白名单外必须读不到
	out.Reset()
	if err := sandbox.RunContext(ctx, cfg, "cat '"+canary+"'"); err == nil {
		it.Status = prepDegraded
		it.Detail = "白名单外文件可读：沙箱边界未生效"
		it.FixHint = "检查内核 Landlock 与 sandbox.abi_ver 配置"
		return it
	}
	it.Status = prepOK
	it.Detail = "白名单内读取成功、越界读取被拒"
	return it
}

// findBrowser 按与 agentic 相同的顺序找可用浏览器：系统 PATH 优先，其次 rod 缓存。
func findBrowser() (string, bool) {
	if p, ok := launcher.LookPath(); ok {
		return p, true
	}
	if p := launcher.NewBrowser().BinPath(); isExecutable(p) {
		return p, true
	}
	return "", false
}

func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

// smokeBrowser 实跑一次 --dump-dom 冒烟，返回 stderr 供诊断。
func smokeBrowser(ctx context.Context, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin,
		"--headless", "--no-sandbox", "--disable-gpu", "--dump-dom", "about:blank")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return strings.TrimSpace(stderr.String()), err
	}
	return "", nil
}

// installBrowser 通过 go-rod 下载 Chromium 到 rod 默认缓存目录。
//
// 不提供"选源"开关：rod 的 fetchup 会并行探测 Google / NPM / Playwright 三个源
// （各拉 64KB 测速）并选最快的，用户无需也无法判断哪个快。
// rod 的下载日志默认写 os.Stdout，会污染 --json 输出；这里改到 stderr。
func installBrowser() error {
	b := launcher.NewBrowser()
	b.Logger = log.New(os.Stderr, "[browser] ", log.LstdFlags)
	_, err := b.Get()
	return err
}

func probePrepBrowser(ctx context.Context) prepItem {
	it := prepItem{Key: "browser"}
	bin, found := findBrowser()
	switch {
	case found:
		if msg, err := smokeBrowser(ctx, bin); err == nil {
			it.Status = prepOK
			it.Detail = bin
			return it
		} else {
			it.Status = prepBlocked
			it.Detail = fmt.Sprintf("%s 启动失败: %s", bin, msg)
			it.FixHint = "系统浏览器可能缺共享库或不兼容；可卸载它（agentic 会优先用系统浏览器）"
		}
	default:
		it.Status = prepMissing
		it.Detail = "未找到可用浏览器（PATH 与 rod 缓存均无）"
		it.FixHint = "运行 `bty prepare --fix --step browser` 下载 Chromium"
	}
	it.fix = func(ctx context.Context) (string, error) {
		if err := installBrowser(); err != nil {
			return "", err
		}
		bin, found := findBrowser()
		if !found {
			return "", errors.New("安装后仍未找到浏览器")
		}
		if msg, err := smokeBrowser(ctx, bin); err != nil {
			return "", fmt.Errorf("安装后启动失败: %s", msg)
		}
		return "已安装: " + bin, nil
	}
	return it
}

func probePrepRoPaths() prepItem {
	it := prepItem{Key: "ro_paths"}
	paths := sandboxRoPaths(cf.DB())
	if len(paths) == 0 {
		it.Status = prepOK
		it.Detail = "未配置额外只读路径"
		return it
	}
	var missing []string
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		it.Status = prepOK
		it.Detail = fmt.Sprintf("%d 条路径均存在", len(paths))
		return it
	}
	it.Status = prepMissing
	it.Detail = "以下路径不存在: " + strings.Join(missing, ", ")
	it.FixHint = "在设置页的 sandbox.ro_paths 配置里清理这些路径"
	return it
}

func probePrepMounts() prepItem {
	it := prepItem{Key: "mounts"}
	var problems []string
	for _, m := range sandboxHostMounts {
		fi, err := os.Stat(m.Src)
		switch {
		case err != nil:
			problems = append(problems, m.Src+"（不存在）")
		case m.Src == "/etc/ssl/certs" && fi.IsDir():
			if ents, err := os.ReadDir(m.Src); err != nil || len(ents) == 0 {
				problems = append(problems, m.Src+"（目录为空）")
			}
		}
	}
	if len(problems) == 0 {
		it.Status = prepOK
		it.Detail = fmt.Sprintf("%d 个宿主文件均存在", len(sandboxHostMounts))
		return it
	}
	it.Status = prepMissing
	it.Detail = fmt.Sprintf("%d 个挂载源有问题:", len(problems))
	for _, p := range problems {
		it.Detail += "\n            - " + p
	}
	it.FixHint = "沙箱内对应文件会缺失，可能导致命令行为异常；/etc/ssl/certs 为空需装 ca-certificates"
	return it
}

func probePrepLinger() prepItem {
	it := prepItem{Key: "linger"}
	u, err := user.Current()
	if err != nil {
		it.Status = prepSkipped
		it.Detail = err.Error()
		return it
	}
	lf := filepath.Join("/var/lib/systemd/linger", u.Username)
	if _, err := os.Stat(lf); err == nil {
		it.Status = prepOK
		it.Detail = "已开启"
		return it
	}
	it.Status = prepMissing
	it.Detail = "未开启：用户级服务在登出后会被停止"
	it.FixHint = "运行 `loginctl enable-linger " + u.Username + "`"
	it.fix = func(ctx context.Context) (string, error) {
		out, err := exec.Command("loginctl", "enable-linger", u.Username).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		return "已开启 linger", nil
	}
	return it
}

// Prepare 是 `bty prepare` 子命令：环境自检，默认只报告，--fix 才修复。
// 退出码：0=全部 ok/skipped，1=存在需要处理的项（--json 时同样）。
func Prepare(ctx context.Context, cmd *cli.Command) error {
	port := cmd.Int("port")
	wd := cmd.String("workdir")
	if wd == "" {
		u, err := user.Current()
		if err != nil {
			return err
		}
		wd = filepath.Join(u.HomeDir, ".local", "share", "botany")
	}
	only := strings.TrimSpace(cmd.String("step"))
	if only != "" && !knownPrepStep(only) {
		return fmt.Errorf("未知步骤 %q（可选: %s）", only, strings.Join(prepStepKeys, ", "))
	}
	fix := cmd.Bool("fix")

	loadConfig(port, wd)

	items := probePrepSteps(ctx, only)
	bad := 0
	for i := range items {
		it := &items[i]
		if fix && it.fix != nil && it.Status != prepOK {
			msg, err := it.fix(ctx)
			if err != nil {
				it.Status = prepBlocked
				it.Detail = it.Detail + "（修复失败: " + err.Error() + "）"
			} else {
				again := probePrepStep(ctx, it.Key)
				if again.Status == prepOK && msg != "" {
					again.Detail = msg
				}
				*it = again
			}
		}
		if it.Status != prepOK && it.Status != prepSkipped {
			bad++
		}
	}
	if cmd.Bool("json") {
		return printPrepJSON(items)
	}
	for _, it := range items {
		printPrepItem(it)
	}
	fmt.Printf("\n共 %d 项，%d 项需要处理\n", len(items), bad)
	if bad > 0 {
		return cli.Exit("", 1)
	}
	return nil
}

// prepItemView / prepSummary / prepReport 是 --json 的输出结构，也是以后
// Web 「系统状态」接口的响应体形状（界面与脚本吃同一份）。
type prepItemView struct {
	Key     string     `json:"key"`
	Status  prepStatus `json:"status"`
	Detail  string     `json:"detail"`
	FixHint string     `json:"fix_hint,omitempty"`
	Fixable bool       `json:"fixable"`
}

type prepSummary struct {
	Total int `json:"total"`
	OK    int `json:"ok"`
	Needs int `json:"needs_action"`
}

type prepReport struct {
	Items   []prepItemView `json:"items"`
	Summary prepSummary    `json:"summary"`
}

// buildPrepReport 把探测结果组装成 JSON 报告体（CLI --json 与后续 Web 接口共用）。
func buildPrepReport(items []prepItem) prepReport {
	rep := prepReport{Items: make([]prepItemView, 0, len(items))}
	for _, it := range items {
		rep.Items = append(rep.Items, prepItemView{
			Key:     it.Key,
			Status:  it.Status,
			Detail:  it.Detail,
			FixHint: it.FixHint,
			Fixable: it.fix != nil,
		})
		if it.Status == prepOK || it.Status == prepSkipped {
			rep.Summary.OK++
		}
	}
	rep.Summary.Total = len(items)
	rep.Summary.Needs = rep.Summary.Total - rep.Summary.OK
	return rep
}

func printPrepJSON(items []prepItem) error {
	rep := buildPrepReport(items)
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	if rep.Summary.Needs > 0 {
		return cli.Exit("", 1)
	}
	return nil
}

func knownPrepStep(key string) bool {
	return slices.Contains(prepStepKeys, key)
}

func printPrepItem(it prepItem) {
	fmt.Printf("[%-8s] %-8s %s\n", it.Status, it.Key, it.Detail)
	if it.Status != prepOK && it.FixHint != "" {
		fmt.Printf("            → %s\n", it.FixHint)
	}
}

// 修复入口的两个语义错误：由 HTTP 层翻译成 400。
var (
	errUnknownPrepStep = errors.New("未知步骤")
	errPrepNotFixable  = errors.New("该项不支持自动修复")
)

// prepCache 是 prepare 自检报告在 serve 进程内的缓存。
//
// 与 sbxProbe 同思路：内存里存一份，不设 TTL、不轮询，只在以下两种情况重探：
// 进程内首次读取（has==false）、调用方显式强制刷新（?refresh=1 或修复完成后）。
// 原因是探测本身不便宜（boundary 要 fork 沙箱、browser 要跑冒烟测），而环境状况
// 不会自己变——只有用户动手改配置/装东西才需要重新看。
var prepCache struct {
	mu  sync.Mutex
	rep prepReport
	at  time.Time
	has bool
}

// cachedPrepReport 返回自检报告；force 为真或缓存为空时重跑全量探测并刷新缓存。
//
// 探测过程不持锁：一次全量探测可能耗时几十秒（browser 冒烟），持锁会让并发的
// 读请求全部排队。极端情况下两个调用者会各探一次，代价只是重复劳动，结果一致。
func cachedPrepReport(ctx context.Context, force bool) prepReport {
	prepCache.mu.Lock()
	if prepCache.has && !force {
		rep := prepCache.rep
		prepCache.mu.Unlock()
		return rep
	}
	prepCache.mu.Unlock()

	rep := buildPrepReport(probePrepSteps(ctx, ""))

	prepCache.mu.Lock()
	prepCache.rep, prepCache.at, prepCache.has = rep, time.Now(), true
	prepCache.mu.Unlock()
	return rep
}

// fixPrepStep 执行指定步骤的一键修复，返回修复后的最新报告。
//
// 未知 key → errUnknownPrepStep；该项没有自动修复能力 → errPrepNotFixable；
// fix 自身失败的错误原样返回（同时仍带回最新报告，让界面能看到失败后的状态）。
// 无论成败都以一次全量重探测刷新缓存——修复会改动宿主环境，其它项的状态也可能变。
//
// 注意：browser 项的修复要下载 ~400MB 的 Chromium，可能持续数分钟，HTTP 调用方
// 不得给它设短超时。
func fixPrepStep(ctx context.Context, key string) (prepReport, error) {
	if !knownPrepStep(key) {
		return prepReport{}, errUnknownPrepStep
	}
	it := probePrepStep(ctx, key)
	if it.fix == nil {
		return prepReport{}, errPrepNotFixable
	}
	_, ferr := it.fix(ctx)
	rep := cachedPrepReport(ctx, true)
	return rep, ferr
}
