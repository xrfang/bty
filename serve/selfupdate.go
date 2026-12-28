package serve

import (
	"bty/internal"
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/yal"
)

// updVersion 是清单中单个可用版本的信息。
type updVersion struct {
	Arch    string `json:"arch"`
	Version string `json:"version"`
	Sha256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

// updVersions 缓存最近一次检查到的可用版本（安装时按版本号查找制品信息）。
var (
	updMu       sync.RWMutex
	updVersions = map[string]updVersion{}
	// 最近一次成功检查的 unix 时间戳；0=尚未检查过
	updCheckedAt int64
)

// lookupUpdVersion 按版本号查找制品信息。
func lookupUpdVersion(ver string) (updVersion, bool) {
	updMu.RLock()
	defer updMu.RUnlock()
	v, ok := updVersions[ver]
	return v, ok
}

// artifactArch 把运行时 GOARCH 映射为制品库的架构名（与 gateway elfArch 对齐）。
func artifactArch() string {
	if runtime.GOARCH == "amd64" {
		return "x86_64"
	}
	return runtime.GOARCH
}

// startSelfUpdateCheck 启动升级检查后台循环：启动立即检查一次，
// 失败每分钟重试直到成功，成功后退回每小时检查。未注册 gateway 时静默空转。
func startSelfUpdateCheck(db *sql.DB) {
	go func() {
		interval := time.Duration(0) // 0=立即
		for {
			time.Sleep(interval)
			url := loadAgentConfig(db, "agent.reg_url")
			key := loadAgentConfig(db, "agent.reg_key")
			if url == "" || key == "" {
				interval = time.Hour
				continue
			}
			if checkForUpdate(db, url, key) {
				interval = time.Hour
			} else {
				interval = time.Minute
			}
		}
	}()
}

// checkForUpdate 实际发起一次升级检查：拉版本清单，收集本架构全部条目。
// 返回是否成功；失败仅记日志，由调用方决定重试节奏。
func checkForUpdate(db *sql.DB, gwURL, apiKey string) bool {
	req, _ := http.NewRequest(http.MethodGet, gwURL+"/api/agent/updates", nil)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		yal.Log("selfupdate: 检查失败 err={{err}}", "err", err.Error())
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		yal.Log("selfupdate: 检查失败 status={{status}}", "status", resp.Status)
		return false
	}
	var body struct {
		Data struct {
			Updates []updVersion `json:"updates"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		yal.Log("selfupdate: 响应解析失败 err={{err}}", "err", err.Error())
		return false
	}
	arch := artifactArch()
	updMu.Lock()
	updVersions = map[string]updVersion{}
	updCheckedAt = time.Now().Unix()
	var vers []updVersion
	for _, u := range body.Data.Updates {
		if u.Arch == arch {
			vers = append(vers, u)
			updVersions[u.Version] = u
		}
	}
	updMu.Unlock()
	yal.Log("selfupdate: 检查成功 arch={{arch}} versions={{n}}", "arch", arch, "n", len(vers))
	return true
}

// handleGetUpdateState 返回升级检查状态（已登录用户）。
func handleGetUpdateState(_ *arg.Args, w http.ResponseWriter, r *http.Request) any {
	// 最近一次升级的备份（FinishUpgrade 归档后 rollback.md 才存在）；无则空串。
	// 目录与 rollback.md 双重检查，任一缺失都不提示。
	backupDir := internal.UpgradeBackupPath(cf.Path())
	rollback := filepath.Join(backupDir, "rollback.md")
	var backupAt int64
	if fi, err := os.Stat(backupDir); err != nil || !fi.IsDir() {
		backupDir, rollback = "", ""
	} else if _, err := os.Stat(rollback); err != nil {
		backupDir, rollback = "", ""
	} else {
		backupAt = fi.ModTime().Unix()
	}
	updMu.RLock()
	vers := make([]updVersion, 0, len(updVersions))
	for _, v := range updVersions {
		vers = append(vers, v)
	}
	checkedAt := updCheckedAt
	updMu.RUnlock()
	// 版本降序，与 gateway 清单口径一致
	sort.Slice(vers, func(i, j int) bool {
		return internal.VersionRank(vers[i].Version) > internal.VersionRank(vers[j].Version)
	})
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"self":         internal.Version(),
		"versions":     vers,
		"checked_at":   checkedAt,
		"backup_dir":   backupDir,
		"rollback_doc": rollback,
		"backup_at":    backupAt,
	})
}

// handleCheckUpdate 立即发起一次升级检查（手工触发）。
func handleCheckUpdate(_ *arg.Args, w http.ResponseWriter, r *http.Request) any {
	db := cf.DB()
	url := loadAgentConfig(db, "agent.reg_url")
	key := loadAgentConfig(db, "agent.reg_key")
	if url == "" || key == "" {
		return hap.Reply(http.StatusConflict).WithHelp("未注册 gateway，无法检查")
	}
	if !checkForUpdate(db, url, key) {
		return hap.Reply(http.StatusInternalServerError).WithHelp("检查失败，请稍后重试")
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"checked": true})
}

// applyUpdate 下载并安装指定版本：库结构无变化、或迁移已产出可用暂存库时，直接替换并重启；
// 还没有暂存库时存好旧二进制、清掉上轮半成品并生成迁移任务后返回，本进程继续运行，
// 等用户完成迁移后重新发起升级。迁移分支先把两份活库一致性复制进备份目录，
// 其余分支的库副本仍由重启换库后的 .old 归档产生。
// 返回响应数据与错误信息（空串=成功）。workdir 是聊天用户的项目目录（任务归属）。
func applyUpdate(v updVersion, workdir string) (map[string]any, string) {
	db := cf.DB()
	gwURL := loadAgentConfig(db, "agent.reg_url")
	key := loadAgentConfig(db, "agent.reg_key")
	if gwURL == "" || key == "" {
		return nil, "未注册 gateway，无法升级"
	}
	req, _ := http.NewRequest(http.MethodGet,
		gwURL+"/api/agent/updates/download?arch="+artifactArch()+"&version="+v.Version, nil)
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "下载失败: " + err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "下载失败: " + resp.Status
	}
	limit := int64(1 << 30)
	if v.Size > 0 {
		limit = v.Size + (1 << 20)
	}
	blob, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, "下载失败: " + err.Error()
	}
	// 优先用下载响应头里的 sha（gateway 直接读库，永远新鲜），避免本地缓存清单过期导致误判
	if want := resp.Header.Get("X-Artifact-Sha256"); want != "" {
		v.Sha256 = want
	}
	// blob 为 gzip 形态，解压后再校验安装
	zr, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		return nil, "制品解压失败: " + err.Error()
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		return nil, "制品解压失败: " + err.Error()
	}
	yal.Log("selfupdate: 下载完成 ver={{ver}} gz={{gz}} raw={{raw}} status={{status}}", "ver", v.Version, "gz", len(blob), "raw", len(raw), "status", resp.Status)
	// 用新二进制自身的 DDL 检查现有库：新版本起不来或检查失败即中止，不安装
	probe, err := internal.ProbeSchema(raw, "agent", cf.Path())
	if err != nil {
		return nil, "升级前数据库结构检查失败: " + err.Error()
	}
	if internal.HasStaged(cf.Path(), "serve") {
		// 暂存库已就绪（LLM 迁移收工）：安装并重启，启动最早期 promote 成组换装；
		// 旧库由换装时的 .old 归档进备份目录，这里不做任何备份动作。
		// 该分支优先于非阻断分支：即使探测恰好非阻断（如 live 库已被 InitTables
		// 补齐），也不能走 PreUpgradeBackup 清空备份目录，避免破坏换装前提。
		if msg := internal.InstallBinary(raw, v.Sha256, internal.AgentService, time.Second); msg != "" {
			return nil, msg
		}
		return map[string]any{"restarting": true, "version": v.Version}, ""
	}
	if !probe.Blocking() {
		// 无不可自愈差异（含纯新增对象，启动时自动补齐）也留二进制备份（覆盖前一次），失败即中止升级
		if _, err := internal.PreUpgradeBackup(cf.Path(), v.Version); err != nil {
			return nil, err.Error()
		}
		if msg := internal.InstallBinary(raw, v.Sha256, internal.AgentService, time.Second); msg != "" {
			return nil, msg
		}
		return map[string]any{"restarting": true, "version": v.Version}, ""
	}
	// 无暂存库：清掉上一轮迁移中断留下的半成品（含本轮不迁的那一库，否则 promote 会换上一轮的库），
	// 再存旧二进制、注册写路径、建迁移任务交给 LLM；不暂存二进制、不安装。
	// 迁移收工后由用户重新发起升级，候选二进制结构检查通过即安装。
	internal.RemoveStagedFiles(cf.Path(), "serve")
	backup, err := internal.PreUpgradeBackup(cf.Path(), v.Version)
	if err != nil {
		return nil, err.Error()
	}
	if err := internal.CopyLiveDBsToBackup(cf.Path(), backup, []string{"botany.db", "tasks.db"}); err != nil {
		return nil, err.Error()
	}
	exe, err := internal.CurrentExecutable()
	if err != nil {
		return nil, err.Error()
	}
	// 数据目录写授权不再在此处全局注册：迁移任务执行时由 task 层在进入系统任务前
	// 调用 EnsureSystemTaskAuth 在当前会话的 guard 实例上授权（serve/agent.go），
	// 授权随会话 guard 生命周期回收，不污染其他会话。

	taskID, err := startUpgradeTask(v, workdir, backup, exe, probe)
	if err != nil {
		return nil, err.Error()
	}
	yal.Log("selfupdate: 需先迁移数据库 ver={{ver}} task={{task}} backup={{backup}}",
		"ver", v.Version, "task", taskID, "backup", backup)
	return map[string]any{
		"upgrade_required": true,
		"task_id":          taskID,
		"pending_version":  v.Version,
		"backup_dir":       backup,
	}, ""
}

// handleApplyUpdate 执行升级：按指定版本下载→校验→结构检查→替换重启，
// 或（库结构有变更且尚无暂存库时）存旧二进制并生成迁移任务，不在本进程安装。
func handleApplyUpdate(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	ver := strings.TrimSpace(r.URL.Query().Get("version"))
	if ver == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("缺少 version 参数")
	}
	uid := arg.GetContext[uint64](a, "uid")
	if v, ok := lookupUpdVersion(ver); ok {
		yal.Log("selfupdate: 开始安装 ver={{ver}} arch={{arch}} size={{size}}", "ver", v.Version, "arch", v.Arch, "size", v.Size)
		data, msg := applyUpdate(v, userDataDir(LoginOf(uid)))
		if msg != "" {
			yal.Log("selfupdate: 安装失败 ver={{ver}} reason={{reason}}", "ver", v.Version, "reason", msg)
			return hap.Reply(http.StatusInternalServerError).WithHelp(msg)
		}
		return hap.Reply(http.StatusOK).WithData(data)
	}
	return hap.Reply(http.StatusNotFound).WithHelp("该版本不在可用清单中，请先检查更新")
}

// pendingUpgrade 是待安装升级的状态：库结构有变更、已建迁移任务、等迁移收工后重新发起安装。
type pendingUpgrade struct {
	Pending bool   `json:"pending"`
	Version string `json:"version"`
	TaskID  string `json:"task_id"`
}

// handleGetPendingUpgrade 查询是否有待安装的升级（需先完成迁移任务）。
func handleGetPendingUpgrade(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	p, err := latestPendingUpgrade()
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("查询待安装升级失败: " + err.Error())
	}
	if p == nil {
		return hap.Reply(http.StatusOK).WithData(pendingUpgrade{})
	}
	return hap.Reply(http.StatusOK).WithData(*p)
}

func registerUpdates() {
	hap.Register(api.New("/api/updates").WithHandlers(
		handler.GET().WithActions(requireLogin, handleGetUpdateState).WithHelp("查询 agent 升级检查状态"),
	))
	hap.Register(api.New("/api/updates/check").WithHandlers(
		handler.POST().WithActions(requireLogin, handleCheckUpdate).WithHelp("立即发起一次升级检查"),
	))
	hap.Register(api.New("/api/updates/apply").WithHandlers(
		handler.POST().WithActions(requireLogin, handleApplyUpdate).WithHelp("执行升级：按版本下载制品并原子替换后重启服务"),
	))
	hap.Register(api.New("/api/updates/pending").WithHandlers(
		handler.GET().WithActions(requireLogin, handleGetPendingUpgrade).WithHelp("查询是否有待迁移数据库后安装的升级"),
	))
}
