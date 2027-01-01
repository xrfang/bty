package serve

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.xrfang.cn/dbop/v2"
	"uuid"
)

// 聊天室角色配置（serve 侧）。
//
// 角色 id 是 serve 本地生成的 uuid v4，同时就是 gateway participant 的 uuid
// （一一对应）。角色内容由 serve 维护；同步器只把 {id, nickname} 全量推给
// gateway，enabled 是纯 serve 侧开关，不同步。
//
// 权限：只有创建者本人能编辑内容/启停/删除；其他用户（含管理员）只读。
// 管理员可见所有用户的所有角色；非管理员只看自己的，且最多 1 个角色。

// chatRoleModel 是角色模型（输出用嵌套对象；未设置时为 null）。
type chatRoleModel struct {
	Vendor string `json:"vendor"`
	Name   string `json:"name"`
}

// chatRoleItem 是角色 API 的输出结构。
type chatRoleItem struct {
	ID          string         `json:"id"`
	Nickname    string         `json:"nickname"`
	Description string         `json:"description"`
	Model       *chatRoleModel `json:"model"`
	Temperature float64        `json:"temperature"`
	Reasoning   string         `json:"reasoning"`
	Prompt      string         `json:"prompt"`
	Owner       string         `json:"owner"`
	Mine        bool           `json:"mine"`
	Enabled     bool           `json:"enabled"`
}

// chatRoleInput 是新建/编辑共用的表单字段。
type chatRoleInput struct {
	Nickname    string
	Description string
	ModelVendor string
	ModelName   string
	Temperature float64
	Reasoning   string
	Prompt      string
}

var (
	errChatRoleNotFound  = errors.New("角色不存在")
	errChatRoleForbidden = errors.New("只有创建者本人可以修改该角色")
)

// chatRoleSelect 统一取角色行并附带创建者显示名（users.name 非空否则 login）。
const chatRoleSelect = `SELECT r.*, COALESCE(NULLIF(u.name, ''), u.login, '') AS owner_name
	FROM chatroom_roles r LEFT JOIN users u ON u.id = r.owner_uid`

// chatRoleRowToItem 把一行角色记录转成输出结构。
func chatRoleRowToItem(row dbop.Record, callerUID uint64) chatRoleItem {
	it := chatRoleItem{
		ID:          row.Str("id"),
		Nickname:    row.Str("nickname"),
		Description: row.Str("description"),
		Temperature: row.Float64("temperature"),
		Reasoning:   row.Str("reasoning"),
		Prompt:      row.Str("prompt"),
		Owner:       row.Str("owner_name"),
		Mine:        row.Int("owner_uid") == int64(callerUID),
		Enabled:     row.Int("enabled") != 0,
	}
	vendor, name := row.Str("model_vendor"), row.Str("model_name")
	if vendor != "" && name != "" {
		it.Model = &chatRoleModel{Vendor: vendor, Name: name}
	}
	return it
}

// listChatRoles 列出角色：管理员看全部，非管理员只看自己的。
func listChatRoles(callerUID uint64, isAdmin bool) []chatRoleItem {
	var rows dbop.Records
	if isAdmin {
		rows = dbop.FetchRows(dbop.Query(cf.DB(), chatRoleSelect+` ORDER BY r.created DESC, r.id`))
	} else {
		rows = dbop.FetchRows(dbop.Query(cf.DB(), chatRoleSelect+
			` WHERE r.owner_uid=? ORDER BY r.created DESC, r.id`, callerUID))
	}
	out := make([]chatRoleItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, chatRoleRowToItem(row, callerUID))
	}
	return out
}

// getChatRole 取单个角色；不可见（不存在或非管理员看他人角色）返回 false。
func getChatRole(callerUID uint64, isAdmin bool, id string) (chatRoleItem, bool) {
	row := dbop.QueryRow(cf.DB(), chatRoleSelect+` WHERE r.id=?`, id)
	if row == nil {
		return chatRoleItem{}, false
	}
	if !isAdmin && row.Int("owner_uid") != int64(callerUID) {
		return chatRoleItem{}, false
	}
	return chatRoleRowToItem(row, callerUID), true
}

// chatRoleOwner 返回角色创建者 uid；不存在返回 errChatRoleNotFound。
func chatRoleOwner(id string) (uint64, error) {
	row := dbop.QueryRow(cf.DB(), `SELECT owner_uid FROM chatroom_roles WHERE id=?`, id)
	if row == nil {
		return 0, errChatRoleNotFound
	}
	return row.Uint("owner_uid"), nil
}

// validateChatRoleInput 校验并规整表单字段。
// 模型必须显式指定，且存在/启用/在创建者 users.models 白名单内（空=不限）。
func validateChatRoleInput(uid uint64, in *chatRoleInput) error {
	in.Nickname = strings.TrimSpace(in.Nickname)
	in.Description = strings.TrimSpace(in.Description)
	in.ModelVendor = strings.TrimSpace(in.ModelVendor)
	in.ModelName = strings.TrimSpace(in.ModelName)
	in.Reasoning = strings.TrimSpace(in.Reasoning)
	if in.Nickname == "" {
		return fmt.Errorf("昵称必填")
	}
	if in.ModelVendor == "" || in.ModelName == "" {
		return fmt.Errorf("模型必填")
	}
	if in.Reasoning == "" {
		return fmt.Errorf("推理档位必填")
	}
	row := dbop.QueryRow(cf.DB(), `SELECT m.id FROM models m JOIN vendors v ON v.id = m.vendor_id
		WHERE v.name = ? AND m.name = ? AND v.is_active = 1 AND m.is_active = 1
		  AND v.owner_uid IN (0, ?)
		ORDER BY (v.owner_uid = ?) DESC, v.id LIMIT 1`,
		in.ModelVendor, in.ModelName, uid, uid)
	if row == nil {
		return fmt.Errorf("模型不存在或不可用: %s / %s", in.ModelVendor, in.ModelName)
	}
	if allowed := userAllowedModelIDs(uid); allowed != nil && !allowed[row.Int("id")] {
		return fmt.Errorf("无权使用该模型: %s / %s", in.ModelVendor, in.ModelName)
	}
	return nil
}

// createChatRole 新建角色：本地生成 uuid v4 作为 id；非管理员最多 1 个。
func createChatRole(callerUID uint64, isAdmin bool, in chatRoleInput) (chatRoleItem, error) {
	if err := validateChatRoleInput(callerUID, &in); err != nil {
		return chatRoleItem{}, err
	}
	if !isAdmin {
		row := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) AS n FROM chatroom_roles WHERE owner_uid=?`, callerUID)
		if row != nil && row.Int("n") >= 1 {
			return chatRoleItem{}, fmt.Errorf("非管理员最多只能创建 1 个角色")
		}
	}
	id := uuid.NewV4().String()
	dbop.Exec(cf.DB(), `INSERT INTO chatroom_roles
		(id, owner_uid, nickname, description, model_vendor, model_name, temperature, reasoning, prompt)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		id, callerUID, in.Nickname, in.Description, in.ModelVendor, in.ModelName,
		in.Temperature, in.Reasoning, in.Prompt)
	wakeChatRoleSync()
	it, _ := getChatRole(callerUID, isAdmin, id)
	return it, nil
}

// updateChatRole 编辑角色内容（仅创建者本人）。
func updateChatRole(callerUID uint64, isAdmin bool, id string, in chatRoleInput) (chatRoleItem, error) {
	owner, err := chatRoleOwner(id)
	if err != nil {
		return chatRoleItem{}, err
	}
	if owner != callerUID {
		return chatRoleItem{}, errChatRoleForbidden
	}
	if err := validateChatRoleInput(callerUID, &in); err != nil {
		return chatRoleItem{}, err
	}
	dbop.Exec(cf.DB(), `UPDATE chatroom_roles SET nickname=?, description=?, model_vendor=?,
		model_name=?, temperature=?, reasoning=?, prompt=?, updated=unixepoch()
		WHERE id=? AND owner_uid=?`,
		in.Nickname, in.Description, in.ModelVendor, in.ModelName,
		in.Temperature, in.Reasoning, in.Prompt, id, callerUID)
	wakeChatRoleSync()
	it, _ := getChatRole(callerUID, isAdmin, id)
	return it, nil
}

// setChatRoleEnabled 启停角色（仅创建者本人）。
func setChatRoleEnabled(callerUID uint64, id string, enabled bool) error {
	owner, err := chatRoleOwner(id)
	if err != nil {
		return err
	}
	if owner != callerUID {
		return errChatRoleForbidden
	}
	dbop.Exec(cf.DB(), `UPDATE chatroom_roles SET enabled=?, updated=unixepoch() WHERE id=? AND owner_uid=?`,
		enabled, id, callerUID)
	return nil
}

// deleteChatRole 删除角色（仅创建者本人）。
func deleteChatRole(callerUID uint64, id string) error {
	owner, err := chatRoleOwner(id)
	if err != nil {
		return err
	}
	if owner != callerUID {
		return errChatRoleForbidden
	}
	dbop.Exec(cf.DB(), `DELETE FROM chatroom_roles WHERE id=? AND owner_uid=?`, id, callerUID)
	wakeChatRoleSync()
	return nil
}

// —— 同步器：把角色清单（{id, nickname}，含停用角色）全量推给 gateway ——

var chatRoleSyncOnce sync.Once

// chatRoleSyncWake 容量 1 的唤醒通道：CRUD 变更后非阻塞 signal，触发一次
// best-effort 立即同步；信号留存在通道里直到被消费，不会丢。
var chatRoleSyncWake = make(chan struct{}, 1)

// wakeChatRoleSync 非阻塞地发出同步唤醒信号。
func wakeChatRoleSync() {
	select {
	case chatRoleSyncWake <- struct{}{}:
	default:
	}
}

// syncChatRoles 读全表角色并 PUT 到 gateway /api/chat/participants/sync。
// 未注册或不可达时只记日志返回，不报错（best-effort）。
func syncChatRoles() {
	db := cf.DB()
	url := strings.TrimRight(loadAgentConfig(db, "agent.reg_url"), "/")
	key := loadAgentConfig(db, "agent.reg_key")
	if url == "" || key == "" {
		chatlog("chatrole_sync_skip", "reason", "未注册 gateway")
		return
	}
	rows := dbop.FetchRows(dbop.Query(db, `SELECT id, nickname FROM chatroom_roles ORDER BY id`))
	items := make([]map[string]string, 0, len(rows))
	for _, r := range rows {
		items = append(items, map[string]string{"uuid": r.Str("id"), "nickname": r.Str("nickname")})
	}
	body, err := json.Marshal(map[string]any{"participants": items})
	if err != nil {
		chatlog("chatrole_sync_fail", "err", err.Error())
		return
	}
	req, err := http.NewRequest(http.MethodPut, url+"/api/chat/participants/sync", bytes.NewReader(body))
	if err != nil {
		chatlog("chatrole_sync_fail", "err", err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		chatlog("chatrole_sync_fail", "err", err.Error())
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		chatlog("chatrole_sync_fail", "status", resp.Status)
		return
	}
	chatlog("chatrole_sync_ok", "count", len(items))
}

// startChatRoleSync 启动后台同步 goroutine：每 60s 定时对账 + 监听唤醒通道。
// 进程内只启动一次（与 startGatewayClient 同生命周期）。
func startChatRoleSync(db *sql.DB) {
	chatRoleSyncOnce.Do(func() {
		go func() {
			syncChatRoles()
			t := time.NewTicker(60 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-t.C:
					syncChatRoles()
				case <-chatRoleSyncWake:
					syncChatRoles()
				}
			}
		}()
	})
}
