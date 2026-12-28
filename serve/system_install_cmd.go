package serve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
)

// installCmdRequest 是生成安装命令的请求参数（前端传入 chat 当前模型）。
type installCmdRequest struct {
	Items  []string `json:"items"`
	Vendor string   `json:"vendor"`
	Model  string   `json:"model"`
}

// installCmdResult 是生成安装命令的结果。Command 为空且 Error 非空表示已降级：
// 前端按 Manual（勾选条目的显示名）提示用户手动安装。Items 是命令里最终包含的包名。
type installCmdResult struct {
	Command string   `json:"command"`
	Items   []string `json:"items"`
	Manual  []string `json:"manual"`
	Cached  bool     `json:"cached"`
	Model   string   `json:"model"`
	Error   string   `json:"error"`
}

// installCmdTimeout 是单次模型调用超时；失败即换下一个候选模型。
const installCmdTimeout = 10 * time.Second

// installCmdFallbackMax 是前端传入模型之外最多再退避的模型数。
const installCmdFallbackMax = 2

// installCmdErrMax 是降级原因的最大长度（按 rune 计）。
const installCmdErrMax = 200

// installCmdPrefixRe 是安装命令前缀形态：sudo <管理器> install -y [-y] <包名...>。
var installCmdPrefixRe = regexp.MustCompile(`^sudo\s+\S+\s+install\s+-y(\s+-y)?\s+\S`)

// installCmdTokenRe 是命令里每个 token 允许的字符集。
var installCmdTokenRe = regexp.MustCompile(`^[A-Za-z0-9.+_-]+$`)

// installCmdManagerAliases 是探测到的管理器名在命令里可接受的包管理器名。
var installCmdManagerAliases = map[string][]string{
	"apt":    {"apt", "apt-get"},
	"dnf":    {"dnf"},
	"yum":    {"yum"},
	"pacman": {"pacman"},
	"zypper": {"zypper"},
	"apk":    {"apk"},
}

// installCmdCall 是执行一次模型调用的函数，抽成变量便于单测注入桩（不连网络）。
var installCmdCall = callInstallCmdModel

var installCmdCache = struct {
	mu sync.Mutex
	m  map[string]string
}{m: make(map[string]string)}

// resetInstallCmdCache 清空安装命令缓存（供测试用）。
func resetInstallCmdCache() {
	installCmdCache.mu.Lock()
	defer installCmdCache.mu.Unlock()
	installCmdCache.m = make(map[string]string)
}

// installCmdCacheKey 按系统指纹与排序后的条目算缓存键，同输入不重复调模型。
func installCmdCacheKey(sys recSystem, items []recItem) string {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	sort.Strings(ids)
	raw := strings.Join([]string{
		sys.Manager, sys.DistroID, sys.DistroVersion, sys.PythonPrefix,
		strings.Join(ids, ","),
	}, "|")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// buildInstallPrompt 拼模型输入：系统指纹 + 条目清单 + 输出格式约束。
func buildInstallPrompt(sys recSystem, items []recItem) string {
	var b strings.Builder
	b.WriteString("系统指纹：\n")
	fmt.Fprintf(&b, "- 发行版：%s（ID=%s, ID_LIKE=%s, VERSION_ID=%s）\n",
		sys.PrettyName, sys.DistroID, sys.DistroIDLike, sys.DistroVersion)
	if sys.Manager == "" {
		b.WriteString("- 包管理器：未探测到，按发行版选最常见的一个\n")
	} else {
		fmt.Fprintf(&b, "- 包管理器：%s\n", sys.Manager)
	}
	fmt.Fprintf(&b, "- Python：%s（前缀 %s，版本 %s）\n",
		sys.PythonPath, sys.PythonPrefix, sys.PythonVersion)
	b.WriteString("\n勾选的软件清单：\n")
	for _, it := range items {
		fmt.Fprintf(&b, "- %s：%s\n", it.ID, it.Desc)
	}
	b.WriteString("\n请按输出规则给出安装命令，只输出一行命令。")
	return b.String()
}

// validateInstallCmd 校验模型返回的安装命令：单行、形态为
// sudo <包管理器> install -y <包名...>、manager 与探测结果一致、token 只含安全字符。
func validateInstallCmd(cmd, manager string) error {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return errors.New("命令为空")
	}
	if strings.ContainsAny(cmd, "\r\n") {
		return errors.New("命令必须是单行")
	}
	if !installCmdPrefixRe.MatchString(cmd) {
		return errors.New("命令前缀不符合 sudo <包管理器> install -y 形态")
	}
	fields := strings.Fields(cmd)
	for _, tok := range fields {
		if !installCmdTokenRe.MatchString(tok) {
			return fmt.Errorf("命令含非法字符: %q", tok)
		}
	}
	// fields[0]=sudo fields[1]=管理器 fields[2]=install fields[3]=-y [fields[4]=-y] 其余为包名
	if !installCmdManagerMatch(fields[1], manager) {
		return fmt.Errorf("包管理器与系统不符: %q", fields[1])
	}
	rest := fields[4:]
	if len(rest) > 0 && rest[0] == "-y" {
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return errors.New("命令没有包名")
	}
	return nil
}

// installCmdManagerMatch 判断命令里的包管理器是否是探测到的那个（含别名）。
func installCmdManagerMatch(got, manager string) bool {
	if manager == "" {
		return true
	}
	if got == manager {
		return true
	}
	return slices.Contains(installCmdManagerAliases[manager], got)
}

// installCmdPackages 从已校验的命令里取出包名列表（去掉前缀与 -y）。
func installCmdPackages(cmd string) []string {
	fields := strings.Fields(strings.TrimSpace(cmd))
	if len(fields) < 5 {
		return nil
	}
	rest := fields[4:]
	if len(rest) > 0 && rest[0] == "-y" {
		rest = rest[1:]
	}
	return rest
}

// callInstallCmdModel 走现有 vendor client + install 系统任务定义发一次 Emit。
func callInstallCmdModel(m *modelInfo, def *SystemTaskDef, prompt string) (string, error) {
	client, err := newVendorClient(m, "")
	if err != nil {
		return "", err
	}
	client.SetModel(m.Model, resolveReasoning(def.Reasoning, m.Dialect))
	client.SetMaxToken(def.MaxTokens)
	client.SetMaxRounds(def.MaxRounds)
	client.SetSystemPrompt(def.Prompt)
	ctx, cancel := context.WithTimeout(context.Background(), installCmdTimeout)
	defer cancel()
	ans, err := client.Emit(ctx, openai.UserText(prompt), openai.UseTemperature(def.Temperature))
	if err != nil {
		return "", err
	}
	return installCmdText(ans), nil
}

// installCmdText 取模型回复里的纯文本（去掉 think 块与首尾空白）。
func installCmdText(ans *openai.Message) string {
	if ans == nil {
		return ""
	}
	var sb strings.Builder
	for _, cp := range ans.Content {
		if cp.Type == "text" {
			sb.WriteString(cp.Text)
		}
	}
	return strings.TrimSpace(stripThinkTags(sb.String()))
}

// installCmdCandidate 是一个候选模型（vendor + model 名）。
type installCmdCandidate struct {
	Vendor string
	Model  string
}

// installCmdCandidates 返回候选模型序列：前端传入的模型在前，
// 其后按 models 表补该用户可用的其它模型，最多补 installCmdFallbackMax 个。
func installCmdCandidates(uid uint64, req installCmdRequest) []installCmdCandidate {
	seen := map[string]bool{}
	out := make([]installCmdCandidate, 0, 1+installCmdFallbackMax)
	add := func(vendor, model string) {
		if vendor == "" || model == "" {
			return
		}
		key := vendor + "\x00" + model
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, installCmdCandidate{Vendor: vendor, Model: model})
	}
	add(req.Vendor, req.Model)
	rows := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT v.name AS vendor, m.name AS model FROM models m
		JOIN vendors v ON v.id = m.vendor_id
		WHERE m.is_active = 1 AND v.is_active = 1 AND v.owner_uid IN (0, ?)
		ORDER BY (v.owner_uid = ?) DESC, m.id`, uid, uid))
	for _, row := range rows {
		if len(out) >= 1+installCmdFallbackMax {
			break
		}
		add(row.Str("vendor"), row.Str("model"))
	}
	return out
}

// truncateErr 把失败原因截断到 installCmdErrMax 个 rune。
func truncateErr(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= installCmdErrMax {
		return string(runes)
	}
	return string(runes[:installCmdErrMax])
}

// generateInstallCmd 生成安装命令：命中缓存直接返回；否则按候选模型依次尝试，
// 成功且校验通过即缓存并返回；全部失败降级为手动物品清单 + 原因。
func generateInstallCmd(uid uint64, sys recSystem, items []recItem, req installCmdRequest) installCmdResult {
	res := installCmdResult{}
	if len(items) == 0 {
		res.Error = "没有选择任何软件"
		return res
	}
	key := installCmdCacheKey(sys, items)
	installCmdCache.mu.Lock()
	cmd, ok := installCmdCache.m[key]
	installCmdCache.mu.Unlock()
	if ok {
		res.Command = cmd
		res.Items = installCmdPackages(cmd)
		res.Cached = true
		return res
	}

	def := getSystemTaskDef("install")
	prompt := buildInstallPrompt(sys, items)
	var lastErr string
	for _, cand := range installCmdCandidates(uid, req) {
		if def == nil {
			lastErr = "缺少 install 任务定义"
			break
		}
		m, err := GetModelByName(cf.DB(), uid, cand.Vendor, cand.Model)
		if err != nil {
			lastErr = fmt.Sprintf("模型 %s/%s 不可用: %v", cand.Vendor, cand.Model, err)
			continue
		}
		out, err := installCmdCall(m, def, prompt)
		if err != nil {
			lastErr = fmt.Sprintf("模型 %s/%s 调用失败: %v", cand.Vendor, cand.Model, err)
			continue
		}
		if err := validateInstallCmd(out, sys.Manager); err != nil {
			lastErr = fmt.Sprintf("模型 %s/%s 输出不合规: %v", cand.Vendor, cand.Model, err)
			continue
		}
		cmd = strings.TrimSpace(out)
		installCmdCache.mu.Lock()
		installCmdCache.m[key] = cmd
		installCmdCache.mu.Unlock()
		res.Command = cmd
		res.Items = installCmdPackages(cmd)
		res.Model = cand.Model
		return res
	}
	if lastErr == "" {
		lastErr = "没有可用的模型"
	}
	for _, it := range items {
		res.Manual = append(res.Manual, it.Name)
	}
	res.Error = truncateErr(lastErr)
	return res
}
