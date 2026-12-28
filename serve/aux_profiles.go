package serve

import (
	"bty/assets"
	"database/sql"
	"encoding/json"
	"errors"
	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"strings"
)

// ========== session 运行参数默认值（最低兜底层）==========
//
// 拆掉 session kind 后，全系统只有一份默认参数集：config 表 chat.params 行
//
// TODO: 装配层接入 pref/skill 覆盖机制后，覆盖链叠加在这层之上。

const (
	defaultTemperature = 0.5  // 兼顾对话自然度与工具调用稳定性
	defaultMaxTokens   = 4096 // 常规回复足够，长输出可在界面调高
	defaultMaxRounds   = 100  // 工具调用轮数熔断上限（宽裕）
	defaultReasoning   = "low"
)

// ErrNoProfileReady 表示系统任务模型未配置（model_id 为 NULL 或模型被删除）。
var ErrNoProfileReady = errors.New("no LLM profile ready for chat")

// ErrModelNotAvailable 表示用户指定的 vendor/model 不存在或未启用。
var ErrModelNotAvailable = errors.New("specified model is not available")

// modelInfo 是已解析的可用模型连接信息（vendors JOIN models 一行）。
type modelInfo struct {
	APIKey       string
	BaseURL      string
	Vendor       string
	Model        string
	Image        int               // 1=支持图片输入
	Dialect      map[string]any    // 参数方言映射（当前仅 reasoning）
	ExtraHeaders map[string]string // 厂商自定义 HTTP header（json 解析自 vendors.extra_hdr）
}

// resolveReasoning 按模型 dialect 映射 reasoning 值。
// 没有配置或没有对应映射时原样返回；映射目标为 auto 时返回 auto，
// 由 Client 按现有语义处理（不发送 reasoning 参数）。
func resolveReasoning(reasoning string, dialect map[string]any) string {
	defer act.Catch(nil)
	if len(dialect) > 0 {
		rm := dialect["reasoning"].(map[string]any)
		if v := rm[reasoning]; v != nil {
			return v.(string)
		}
	}
	return reasoning
}

// GetModelByName 按 uid 解析 vendor/model：可见全局行与本人私有行；
// 同名供应商存在个人版时优先个人版，避免借用他人私有配置。
func GetModelByName(db *sql.DB, uid uint64, vendorName, modelName string) (*modelInfo, error) {
	row := db.QueryRow(`SELECT v.api_key, v.base_url, v.name, m.name, m.image, m.dialect, v.extra_hdr
		FROM models m
		JOIN vendors v ON v.id = m.vendor_id
		WHERE v.name = ?
		  AND m.name = ?
		  AND v.is_active = 1
		  AND m.is_active = 1
		  AND v.owner_uid IN (0, ?)
		ORDER BY (v.owner_uid = ?) DESC, v.id
		LIMIT 1`, vendorName, modelName, uid, uid)
	var m modelInfo
	var dialectJSON, extraHeadersJSON string
	if err := row.Scan(&m.APIKey, &m.BaseURL, &m.Vendor, &m.Model, &m.Image, &dialectJSON, &extraHeadersJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrModelNotAvailable
		}
		return nil, err
	}
	if dialectJSON != "" {
		json.Unmarshal([]byte(dialectJSON), &m.Dialect)
	}
	if extraHeadersJSON != "" && extraHeadersJSON != "{}" {
		json.Unmarshal([]byte(extraHeadersJSON), &m.ExtraHeaders)
	}
	return &m, nil
}

// chatParam 容纳一次 LLM 调用所需的全部运行参数（session 参数的最低兜底层）。
type chatParam struct {
	Temperature float64
	MaxTokens   int
	MaxRounds   int
	Reasoning   string
	Prompt      string // 底座提示词（config: chat.prompt）
}

// Load 填满 chatParam：参数取骨架默认（config 行缺失时回落代码默认值），prompt 读 config。
func (cp *chatParam) Load(db *sql.DB) {
	cp.Temperature = defaultTemperature
	cp.MaxTokens = defaultMaxTokens
	cp.MaxRounds = defaultMaxRounds
	cp.Reasoning = defaultReasoning
	cp.Prompt = assets.ChatPrompt()
	db.QueryRow("SELECT val FROM config WHERE key=?", chatPromptKey).Scan(&cp.Prompt)
	var skeleton string
	if db.QueryRow("SELECT val FROM config WHERE key=?", chatParamsKey).Scan(&skeleton) == nil {
		applySkeletonDefaults(cp, skeleton)
	}
}

// chatParamsKey 是聊天默认参数在 config 表中的键名（单行 JSON）。
const chatParamsKey = "chat.params"

// chatParamsJSON 是聊天默认参数的初始值；调参数只需改配置行，不必改代码发版。
const chatParamsJSON = `{"temperature":0.5,"max_tokens":4096,"max_rounds":100,"reasoning":"low"}`

// ensureChatParams 注册聊天默认参数配置行：不存在则写入初始 JSON，已存在不覆盖。
// usage 留空：该行由专用管理界面维护，不出现在工具配置列表。
func ensureChatParams(db *sql.DB) {
	ensureConfigRow(db, chatParamsKey, chatParamsJSON, "", 0)
}

// ensureConfigRow 注册单个 config 行（保行存在，不覆盖已有值）。
func ensureConfigRow(db *sql.DB, key, val, usage string, redacted int) {
	var cur string
	if db.QueryRow("SELECT val FROM config WHERE key=?", key).Scan(&cur) == nil {
		return
	}
	dbop.Exec(db, "INSERT INTO config (key, val, usage, redacted) VALUES (?, ?, ?, ?)",
		key, val, usage, redacted)
}

// applySkeletonDefaults 用配置行的 JSON 覆盖骨架默认参数；
// 字段缺失或取值非法时保持代码内置默认值。
func applySkeletonDefaults(cp *chatParam, raw string) {
	var v struct {
		Temperature *float64 `json:"temperature"`
		MaxTokens   *int     `json:"max_tokens"`
		MaxRounds   *int     `json:"max_rounds"`
		Reasoning   *string  `json:"reasoning"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return
	}
	if v.Temperature != nil && *v.Temperature >= 0 && *v.Temperature <= 2 {
		cp.Temperature = *v.Temperature
	}
	if v.MaxTokens != nil && *v.MaxTokens > 0 {
		cp.MaxTokens = *v.MaxTokens
	}
	if v.MaxRounds != nil && *v.MaxRounds > 0 {
		cp.MaxRounds = *v.MaxRounds
	}
	if v.Reasoning != nil && *v.Reasoning != "" {
		cp.Reasoning = *v.Reasoning
	}
}

// userAllowedModelIDs 返回用户的可用模型 id 集合；返回 nil 表示不限制（全部 active 模型可用）。
// users.models 空串或解析失败按"不限制"处理；JSON 数组（含空数组）为限制模式。
func userAllowedModelIDs(uid uint64) map[int64]bool {
	u := getUserByID(uid)
	if u == nil {
		return nil
	}
	return parseModelIDList(u.Str("models"))
}

// parseModelIDList 解析 users.models 取值；返回 nil 表示不限制。
// 空串或 "all" = 不限制；JSON 数组（含空数组）= 限制模式，空数组表示不允许任何模型。
func parseModelIDList(raw string) map[int64]bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "all" {
		return nil
	}
	var ids []int64
	if json.Unmarshal([]byte(raw), &ids) != nil {
		return nil
	}
	set := make(map[int64]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

// validModelIDList 校验 users.models 的入参：空串或 "all"（不限制）或 JSON 整数数组。
func validModelIDList(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "all" {
		return true
	}
	var ids []int64
	return json.Unmarshal([]byte(raw), &ids) == nil
}
