package serve

import (
	"bty/internal"
	"database/sql"
	"strconv"
	"strings"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/yal"
)

var (
	UploadChunk int64 = 1 << 20 // 1MB/片
	UploadConns int64 = 2       // 每 token 最多 2 并发上传
)

const (
	uploadLimitKey           = "upload.max_size"
	defaultUploadLimit int64 = 10 << 20
)

// ensureUploadLimit 注册上传上限配置行（保行存在，不覆盖已有值）。
func ensureUploadLimit(db *sql.DB) {
	ensureConfigRow(db, uploadLimitKey, "10485760", "聊天附件单文件上传上限（字节数）", 0)
}

// uploadLimit 每次上传时从 config 表读取单文件上限（字节），未配置或非法时用默认值。
func uploadLimit() int64 {
	db := cf.DB()
	if db == nil {
		return defaultUploadLimit
	}
	var s string
	if db.QueryRow("SELECT val FROM config WHERE key=?", uploadLimitKey).Scan(&s) == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return defaultUploadLimit
}

func loadConfig(port int, wd string) {
	closeArchiveIndex() // 测试重复 loadConfig 时先关旧索引连接，避免全局状态跨测试污染
	workDir = wd
	cf.Load(port, wd, "serve")
	systemTaskSeeds = loadSystemTaskSeeds()
	ensureToolConfigs(cf.DB())
	ensureSandboxRoPaths(cf.DB())
	ensureChatPrompt(cf.DB())
	ensureSandboxAbiVer(cf.DB())
	ensureSysFsRoot(cf.DB())
	ensureChatParams(cf.DB())
	ensureUploadLimit(cf.DB())
	ensureConfigRow(cf.DB(), archiveRetentionKey, "0", "", 0)
	// TTL 机制已取消（锁态只由用户操作或实态失真变化），此行只做一次性清理：
	// 删掉历史版本留下的 TTL 配置行，避免它继续出现在设置页。
	dbop.Exec(cf.DB(), `DELETE FROM config WHERE key='escape.ttl_hours'`)

	act.SetLogWriter(yal.NewWriter(yal.WithWriterBaseName("chat")))
	chatlog = yal.NewLogger(yal.WithBaseName("chat"))
	uploadlog = yal.NewLogger(yal.WithBaseName("upload"))
	probeLog = yal.NewLogger(yal.WithBaseName("probe"))
	onSinkEvent = func(mesg string, args ...any) {
		chatlog(mesg, args...)
	}
	onMetaEmit = func(sid string, m metaEvent) {
		uid := sessionOwner(sid)
		if uid == 0 {
			return
		}
		pushMetaToUser(uid, sid, m)
	}
}

var (
	cf internal.Config

	// chatlog 是 chat 域的唯一 Emitter。包内通过它直接发事件；
	// chat 包通过 OnSinkEvent 钩子也走到这里（sink 内部事件转发）。
	chatlog   yal.Emitter
	uploadlog yal.Emitter // upload 审计日志，只记元数据
	probeLog  yal.Emitter // probe 探测日志：判定结果 + 失败时上游原始响应
)
