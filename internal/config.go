package internal

import (
	"database/sql"
	"os"
	"path/filepath"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/yal"
)

// DefaultPort 是 bty 服务的默认监听端口
const DefaultPort = 28900

// DefaultGatewayWorkdir 是 gateway 的默认工作目录，
// 与 serve（agent）的 ~/.local/share/botany 严格隔离，禁止共用。
const DefaultGatewayWorkdir = "/var/lib/botany"

// DefaultServeWorkdirRel 是 serve（agent）默认工作目录相对用户 Home 的路径。
const DefaultServeWorkdirRel = ".local/share/botany"

// DataDirPerm 是数据目录的权限位（仅属主可读写执行）。
const DataDirPerm = 0700

type Config struct {
	port   int
	db     *sql.DB
	dbPath string
	logCfg yal.LogConfig
}

func (c Config) Port() int {
	return c.port
}

func (c Config) DB() *sql.DB {
	return c.db
}

func (c Config) Path() string {
	return filepath.Dir(c.dbPath)
}

// GatewayURL 返回 agent 注册时的 gateway URL（agent.reg_url）。
// 未注册到 gateway 时返回空串。
func (c Config) GatewayURL() string {
	var url string
	c.db.QueryRow("SELECT val FROM config WHERE key='agent.reg_url'").Scan(&url)
	return url
}

func (c Config) get[T any](key string, val *T) bool {
	def := *val
	row := c.db.QueryRow("SELECT val FROM config WHERE key=?", key)
	if row.Scan(val) == nil {
		return true
	}
	dbop.Exec(c.db, `INSERT INTO config (key, val) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET val=excluded.val`, key, def)
	return false
}

func (c *Config) Load(port int, workDir, group string) {
	c.port = port
	c.dbPath = filepath.Join(workDir, "botany.db")
	c.db = OpenDB(c.dbPath, group)
	// 日志路径固定为 workdir/logs/，不开放配置（避免被旧值污染）。split / keep / debug / trace 仍可配。
	c.logCfg = yal.LogConfig{Path: filepath.Join(workDir, "logs"), Split: 10 * 1024 * 1024, Keep: 3}
	c.get("log.split", &c.logCfg.Split)
	c.get("log.keep", &c.logCfg.Keep)
	c.get("log.debug", &c.logCfg.Debug)
	c.get("log.trace", &c.logCfg.Trace)
	act.Assert(yal.InitLogging(&c.logCfg))
	hap.WithPanicLogger(func(mesg string, trace []string) {
		pid := os.Getpid()
		yal.Log("PANIC[{{pid}}]: {{err}}", "pid", pid, "err", mesg)
		for _, line := range trace {
			yal.Log("TRACE[{{pid}}]: {{line}}", "pid", pid, "line", line)
		}
	})
}
