// Package gwproto 定义 gateway 与 agent 之间 /conn WebSocket 通道上
// 交换的业务消息协议。gateway 和 serve 双方共用本包，避免类型漂移。
package gwproto

import "encoding/json"

const (
	TypeAuthVerify   = "auth_verify"    // gw -> agent：请求验证用户凭据
	TypeAuthReply    = "auth_reply"     // agent -> gw：验证结果
	TypeOpenDataConn = "open_data_conn" // gw -> agent：请求建立数据面连接
	TypeDataConnAck  = "data_conn_ack"  // agent -> gw：数据面连接确认

	TypeSessionCheck      = "session_check"       // gw -> agent：请求校验浏览器会话有效性
	TypeSessionCheckReply = "session_check_reply" // agent -> gw：会话校验结果
)

// Envelope 是 /conn WS 上所有业务消息的统一信封。Target 仅用于
// gateway 中继跨 agent 消息时的路由（如 sync_fetch 的源 agent 名），
// gateway 不解析 Data payload。
type Envelope struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id"`
	Target    string          `json:"target,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
}

// AuthReplyData 是 auth_reply 的 payload（agent -> gw）。
// Identity 为 agent 侧的用户 uid（十进制串）；agent 不再签发任何 token。
// DeviceUUID 为 agent 登录成功时签发的 device uuid（写入 agent 自己的
// device 表），由 gateway /api/select 种成浏览器 cookie。
type AuthReplyData struct {
	Success    bool   `json:"success"`
	Identity   string `json:"identity,omitempty"`
	DeviceUUID string `json:"device_uuid,omitempty"`
	Error      string `json:"error,omitempty"`
}

// AuthVerifyData 是 auth_verify 的 payload（gw -> agent）。
type AuthVerifyData struct {
	Login  string `json:"login"`
	Passwd string `json:"passwd"`
}

// OpenDataConnData 是 open_data_conn 的 payload（gw -> agent）。
// agent 收到后应向 gateway 数据面端口发起 TCP 连接，首行发送 conn_id
// 完成配对，随后转为纯字节流（配对契约由数据面转发实现）。
type OpenDataConnData struct {
	ConnID   string `json:"conn_id"`
	DataPort int    `json:"data_port"`
}

// SessionCheckData 是 session_check 的 payload（gw -> agent）。
// DeviceUUID 是浏览器携带的 agent 侧 device cookie 值，agent 据此查自己的
// device 表判定会话是否有效。
type SessionCheckData struct {
	DeviceUUID string `json:"device_uuid,omitempty"`
}

// SessionCheckReplyData 是 session_check_reply 的 payload（agent -> gw）。
type SessionCheckReplyData struct {
	Valid bool `json:"valid"`
}

// DataConnAckData 是 data_conn_ack 的 payload（agent -> gw）。
type DataConnAckData struct {
	ConnID  string `json:"conn_id"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// 跨 agent 配置复制（vendor/model）的协议版本。源端 dump 与接收端
// 导入都携带此版本；接收端版本低于源端时拒绝导入，防止新旧节点
// schema 不兼容时静默写坏本地 DB。serve schema 有不兼容变更时递增。
const SyncSchemaVersion = 1

// 配置复制消息（agent -> gw -> agent，gw 纯中继）：
//   - sync_list_agents  agent -> gw：请求在线 agent 名列表，gw 查 agents 表直答
//   - sync_agents_reply gw -> agent：列表应答
//   - sync_fetch        agent -> gw -> 源 agent：请求全量 vendor/model dump
//   - sync_data         源 agent -> gw -> 发起 agent：dump 应答
//   - sync_error        任意环节出错时的应答（目标离线/版本不兼容等）
const (
	TypeSyncListAgents  = "sync_list_agents"
	TypeSyncAgentsReply = "sync_agents_reply"
	TypeSyncFetch       = "sync_fetch"
	TypeSyncData        = "sync_data"
	TypeSyncError       = "sync_error"
)

// SyncAgentsReplyData 是 sync_agents_reply 的 payload（gw -> agent）。
// Agents 不含发起方自身。
type SyncAgentsReplyData struct {
	Agents []string `json:"agents"`
}

// SyncFetchData 是 sync_fetch 的 payload（agent -> gw -> 源 agent）。
// Login/Passwd 为目标 agent 的凭据校验字段，旧版可缺省（向后兼容：
// 未携带时按无凭据处理）。
type SyncFetchData struct {
	SchemaVersion int    `json:"schema_version"`
	Login         string `json:"login,omitempty"`
	Passwd        string `json:"passwd,omitempty"`
}

// SyncVendor 是 dump 中的一个供应商。ExtraHdr 透传 DB 中的 JSON 原文，
// 避免二次解析造成的语义漂移。
type SyncVendor struct {
	Name     string          `json:"name"`
	BaseURL  string          `json:"base_url"`
	APIKey   string          `json:"api_key"`
	ChargeBy string          `json:"charge_by"`
	ExtraHdr json.RawMessage `json:"extra_hdr"`
	IsActive int             `json:"is_active"`
}

// SyncModel 是 dump 中的一个模型，归属供应商用业务身份键
// (VendorName, VendorChargeBy) 表达，与本地自增 id 解耦。
type SyncModel struct {
	VendorName     string  `json:"vendor_name"`
	VendorChargeBy string  `json:"vendor_charge_by"`
	Name           string  `json:"name"`
	Image          int     `json:"image"`
	Thinking       int     `json:"thinking"`
	Dialect        string  `json:"dialect"`
	ContextSize    int     `json:"context_size"`
	IsActive       int     `json:"is_active"`
	PriceInput     float64 `json:"price_input"`
	PriceCached    float64 `json:"price_cached"`
	PriceOutput    float64 `json:"price_output"`
}

// SyncDataData 是 sync_data 的 payload（源 agent -> 发起 agent）。
type SyncDataData struct {
	SchemaVersion int          `json:"schema_version"`
	Vendors       []SyncVendor `json:"vendors"`
	Models        []SyncModel  `json:"models"`
}

// SyncErrorData 是 sync_error 的 payload。
type SyncErrorData struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
