package serve

import (
	"database/sql"

	"go.xrfang.cn/agentic/tools"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai/tool"
)

// bit 把 bool 转为 SQLite 整数（1/0）。
func bit(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ensureToolConfigs 遍历 agentic 暴露的所有可配置工具描述子（tools.Providers），
// 为每个配置项在 config 表建行：val 留空供管理员在 KeysTab 填写，usage/redacted/
// is_multi 取自描述子；已存在不覆盖（保护界面已配置的值）。新增可配置工具只需在
// agentic 侧实现 ToolProvider，此处自动跟随，无需改动 bty。
func ensureToolConfigs(db *sql.DB) {
	for _, p := range tools.Providers() {
		for _, it := range p.Items {
			var val string
			if db.QueryRow("SELECT val FROM config WHERE key=?", it.Key).Scan(&val) == nil {
				continue
			}
			dbop.Exec(db,
				"INSERT INTO config (key, val, usage, redacted, is_multi) VALUES (?, '', ?, ?, ?)",
				it.Key, it.Usage, bit(it.Redacted), bit(it.Multi))
		}
	}
}

// toolConfigGet 返回读取 config 表键值的函数，供工具描述子的 Build 使用：
// 行缺失或空值时返回 ""，Build 据此判定"未配置、不挂载"。
func toolConfigGet() func(string) string {
	return func(key string) string {
		var val string
		var disabled int
		cf.DB().QueryRow("SELECT val, disabled FROM config WHERE key=?", key).Scan(&val, &disabled)
		if disabled == 1 {
			return ""
		}
		return val
	}
}

// providerTools 按用户已配置的值构造全部可配置工具：Build 对必需配置缺失者返回
// nil，此处跳过，避免 LLM 看到永远失败的工具。配置全局生效，next round 生效
// （setupToolbox 每轮 chat 重建）。
func providerTools() []*tool.Tool {
	var out []*tool.Tool
	get := toolConfigGet()
	for _, p := range tools.Providers() {
		if t := p.Build(get); t != nil {
			out = append(out, t)
		}
	}
	return out
}
