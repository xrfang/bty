package gateway

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"bty/internal/keyex"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"

	_ "modernc.org/sqlite" // 注册 sqlite 驱动
)

// 建内存库并写入一行 NULL version、一行正常数据。
func newTestAgentDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TABLE agents (
		name TEXT PRIMARY KEY,
		key_hash TEXT NOT NULL DEFAULT '',
		data_port INTEGER,
		version TEXT,
		created INTEGER NOT NULL,
		updated INTEGER NOT NULL
	)`)
	if err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	_, err = db.Exec(`INSERT INTO agents (name, data_port, version, created, updated) VALUES
		('legacy', NULL, NULL, 1704067200, 1704067200),
		('modern', 41001, '1.2.3', 1704153600, 1704153600)`)
	if err != nil {
		t.Fatalf("插入测试数据失败: %v", err)
	}
	return db
}

// newTestDeviceDB 在测试库里建 device 表并登记为 gateway 主库，
// 使 device 读写层（gwDB）可用。
func newTestDeviceDB(t *testing.T) *sql.DB {
	t.Helper()
	db := newTestAgentDB(t)
	_, err := db.Exec(`CREATE TABLE device (
		uuid TEXT PRIMARY KEY,
		identity TEXT NOT NULL,
		issued INTEGER NOT NULL,
		used INTEGER NOT NULL
	)`)
	if err != nil {
		t.Fatalf("建 device 表失败: %v", err)
	}
	orig := gwDBVar
	gwDBVar = db
	t.Cleanup(func() { gwDBVar = orig })
	return db
}

// newAdminRequest 带有效管理员授权的请求：device 表里 AdminUntil 未过期。
func newAdminRequest(t *testing.T) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/agents", nil)
	identity := &deviceIdentity{AdminUntil: time.Now().Add(time.Hour).Unix()}
	uuid := bindDevice("", marshalIdentity(identity))
	req.AddCookie(&http.Cookie{Name: gwDeviceCookieName, Value: uuid})
	return req
}

// 核心用例：version 为 NULL 的存量行不应导致 500，且映射为空串。
func TestAdminAgentListHandlesNullVersion(t *testing.T) {
	origSec := otpSec
	otpSec = "test-secret"
	t.Cleanup(func() { otpSec = origSec })

	db := newTestDeviceDB(t)
	reply := handleAdminAgentList(db)(nil, httptest.NewRecorder(), newAdminRequest(t)).(hap.ReplySpec)
	if reply.Code != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d: %s", reply.Code, reply.Mesg())
	}
	data, ok := reply.Data.(map[string]any)
	if !ok {
		t.Fatalf("data 类型不符: %T", reply.Data)
	}
	items, ok := data["agents"].([]map[string]any)
	if !ok || len(items) != 2 {
		t.Fatalf("agents 列表不符: %#v", data["agents"])
	}
	byName := map[string]map[string]any{}
	for _, it := range items {
		byName[it["name"].(string)] = it
	}
	legacy := byName["legacy"]
	if legacy == nil {
		t.Fatal("缺少 legacy 行")
	}
	if v, _ := legacy["version"].(string); v != "" {
		t.Fatalf("NULL version 应映射为空串，实际 %#v", legacy["version"])
	}
	if legacy["data_port"] != nil {
		t.Fatalf("NULL data_port 应映射为 nil，实际 %#v", legacy["data_port"])
	}
	if legacy["created"] != int64(1704067200) || legacy["updated"] != int64(1704067200) {
		t.Fatalf("legacy created/updated 不符: created=%#v updated=%#v", legacy["created"], legacy["updated"])
	}
	modern := byName["modern"]
	if modern == nil {
		t.Fatal("缺少 modern 行")
	}
	if modern["version"] != "1.2.3" {
		t.Fatalf("version 不符: %#v", modern["version"])
	}
	if dp, _ := modern["data_port"].(int64); dp != 41001 {
		t.Fatalf("data_port 不符: %#v", modern["data_port"])
	}
	if modern["created"] != int64(1704153600) || modern["updated"] != int64(1704153600) {
		t.Fatalf("modern created/updated 不符: created=%#v updated=%#v", modern["created"], modern["updated"])
	}
}

// 未授权请求应被拒绝。
func TestAdminAgentListRequiresAuth(t *testing.T) {
	origSec := otpSec
	otpSec = "test-secret"
	t.Cleanup(func() { otpSec = origSec })

	db := newTestDeviceDB(t)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/agents", nil)
	reply := handleAdminAgentList(db)(nil, httptest.NewRecorder(), req).(hap.ReplySpec)
	if reply.Code != http.StatusUnauthorized {
		t.Fatalf("无 cookie 应返回 401，实际 %d", reply.Code)
	}
}

// newShortAuthRequest 带有效短授权 cookie 的请求（敏感操作要求 10 分钟内验证过 OTP）。
func newShortAuthRequest(t *testing.T, method, target string) *http.Request {
	t.Helper()
	origSec := otpSec
	otpSec = "test-secret"
	t.Cleanup(func() { otpSec = origSec })
	req := httptest.NewRequest(method, target, nil)
	req.AddCookie(&http.Cookie{Name: shortAuthCookieName, Value: signShortToken(time.Now())})
	return req
}

// newTestArgs 构造带指定参数的 arg.Args（模拟框架解析后的入参）。
func newTestArgs(kv map[string]string) *arg.Args {
	a := arg.Acquire()
	for k, v := range kv {
		a.Add(k, v)
	}
	return a
}

// 列表接口的 data_port 语义：0 归一化为 null 且非外部；-1 为外部；>0 为内部端口。
func TestAdminAgentListDataPortSemantics(t *testing.T) {
	origSec := otpSec
	otpSec = "test-secret"
	t.Cleanup(func() { otpSec = origSec })

	db := newTestDeviceDB(t)
	_, err := db.Exec(`INSERT INTO agents (name, data_port, version, created, updated) VALUES
		('zero_port', 0, 'memo0', 1704240000, 1704240000),
		('ext', -1, 'memo-ext', 1704326400, 1704326400)`)
	if err != nil {
		t.Fatalf("插入测试数据失败: %v", err)
	}

	reply := handleAdminAgentList(db)(nil, httptest.NewRecorder(), newAdminRequest(t)).(hap.ReplySpec)
	if reply.Code != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d: %s", reply.Code, reply.Mesg())
	}
	data := reply.Data.(map[string]any)
	items := data["agents"].([]map[string]any)
	byName := map[string]map[string]any{}
	for _, it := range items {
		byName[it["name"].(string)] = it
	}

	zero := byName["zero_port"]
	if zero == nil {
		t.Fatal("缺少 zero_port 行")
	}
	if zero["data_port"] != nil {
		t.Fatalf("data_port=0 应归一化为 nil，实际 %#v", zero["data_port"])
	}
	if zero["external"] != false {
		t.Fatalf("data_port=0 的 external 应为 false，实际 %#v", zero["external"])
	}

	ext := byName["ext"]
	if ext == nil {
		t.Fatal("缺少 ext 行")
	}
	if ext["external"] != true {
		t.Fatalf("data_port=-1 的 external 应为 true，实际 %#v", ext["external"])
	}
	if dp, _ := ext["data_port"].(int64); dp != -1 {
		t.Fatalf("data_port=-1 应原样返回 -1，实际 %#v", ext["data_port"])
	}

	modern := byName["modern"]
	if modern == nil {
		t.Fatal("缺少 modern 行")
	}
	if modern["external"] != false {
		t.Fatalf("data_port=41001 的 external 应为 false，实际 %#v", modern["external"])
	}
	if dp, _ := modern["data_port"].(int64); dp != 41001 {
		t.Fatalf("data_port 不符: %#v", modern["data_port"])
	}
}

// 创建外部 agent：data_port=-1、version=memo、key_hash=HashAPIKey(apikey)、apikey 格式正确。
func TestAdminCreateExternalAgent(t *testing.T) {
	db := newTestDeviceDB(t)
	req := newShortAuthRequest(t, http.MethodPost, "/api/admin/agents/external")
	args := newTestArgs(map[string]string{"name": "ext-agent", "memo": "  my memo  "})

	reply := handleAdminCreateExternalAgent(db)(args, httptest.NewRecorder(), req).(hap.ReplySpec)
	if reply.Code != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d: %s", reply.Code, reply.Mesg())
	}
	data := reply.Data.(map[string]any)
	apiKey, _ := data["apikey"].(string)
	if !regexp.MustCompile(`^bty-[0-9a-f]{32}$`).MatchString(apiKey) {
		t.Fatalf("apikey 格式不符: %q", apiKey)
	}

	var dataPort sql.NullInt64
	var version, keyHash string
	err := db.QueryRow(`SELECT data_port, version, key_hash FROM agents WHERE name = ?`, "ext-agent").
		Scan(&dataPort, &version, &keyHash)
	if err != nil {
		t.Fatalf("查询新建行失败: %v", err)
	}
	if !dataPort.Valid || dataPort.Int64 != -1 {
		t.Fatalf("data_port 应为 -1，实际 %#v", dataPort)
	}
	if version != "my memo" {
		t.Fatalf("version 应存 memo（去首尾空白），实际 %q", version)
	}
	if keyHash != keyex.HashAPIKey(apiKey) {
		t.Fatalf("key_hash 应为 HashAPIKey(apikey)，实际 %q", keyHash)
	}
}

// 重置外部 agent 密钥：key_hash 变化、新 key 有效、旧 key 失效。
func TestAdminRekeyExternalAgent(t *testing.T) {
	db := newTestDeviceDB(t)
	oldKey := "bty-00000000000000000000000000000000"
	_, err := db.Exec(`INSERT INTO agents (name, key_hash, data_port, version, created, updated) VALUES
		('ext-agent', ?, -1, 'memo', 1704067200, 1704067200)`, keyex.HashAPIKey(oldKey))
	if err != nil {
		t.Fatalf("插入外部 agent 失败: %v", err)
	}

	req := newShortAuthRequest(t, http.MethodPost, "/api/admin/agents/external/rekey")
	args := newTestArgs(map[string]string{"name": "ext-agent"})
	reply := handleAdminRekeyExternalAgent(db)(args, httptest.NewRecorder(), req).(hap.ReplySpec)
	if reply.Code != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d: %s", reply.Code, reply.Mesg())
	}
	newKey, _ := reply.Data.(map[string]any)["apikey"].(string)
	if !regexp.MustCompile(`^bty-[0-9a-f]{32}$`).MatchString(newKey) {
		t.Fatalf("新 apikey 格式不符: %q", newKey)
	}
	if newKey == oldKey {
		t.Fatal("新 apikey 不应与旧 key 相同")
	}

	var keyHash string
	if err := db.QueryRow(`SELECT key_hash FROM agents WHERE name = ?`, "ext-agent").Scan(&keyHash); err != nil {
		t.Fatalf("查询 key_hash 失败: %v", err)
	}
	if keyHash == keyex.HashAPIKey(oldKey) {
		t.Fatal("key_hash 应已变化，旧 key 应失效")
	}
	if keyHash != keyex.HashAPIKey(newKey) {
		t.Fatalf("key_hash 应为 HashAPIKey(新 key)，实际 %q", keyHash)
	}

	// 非外部 agent 重置应返回 400。
	req2 := newShortAuthRequest(t, http.MethodPost, "/api/admin/agents/external/rekey")
	args2 := newTestArgs(map[string]string{"name": "modern"})
	reply2 := handleAdminRekeyExternalAgent(db)(args2, httptest.NewRecorder(), req2).(hap.ReplySpec)
	if reply2.Code != http.StatusBadRequest {
		t.Fatalf("内部 agent 重置应返回 400，实际 %d", reply2.Code)
	}

	// 不存在的 agent 应返回 404。
	req3 := newShortAuthRequest(t, http.MethodPost, "/api/admin/agents/external/rekey")
	args3 := newTestArgs(map[string]string{"name": "no-such-agent"})
	reply3 := handleAdminRekeyExternalAgent(db)(args3, httptest.NewRecorder(), req3).(hap.ReplySpec)
	if reply3.Code != http.StatusNotFound {
		t.Fatalf("不存在的 agent 应返回 404，实际 %d", reply3.Code)
	}
}

// allocateDataPort 语义：-1 不分配并报错；0 视为未分配并正常分配；>0 保持原值。
func TestAllocateDataPortSemantics(t *testing.T) {
	origLow, origHigh := dataPortLow, dataPortHigh
	dataPortLow, dataPortHigh = 42000, 42002
	t.Cleanup(func() { dataPortLow, dataPortHigh = origLow, origHigh })

	db := newTestDeviceDB(t)
	_, err := db.Exec(`INSERT INTO agents (name, data_port, version, created, updated) VALUES
		('ext', -1, 'memo', 1704067200, 1704067200),
		('zero', 0, NULL, 1704067200, 1704067200),
		('used', 42000, NULL, 1704067200, 1704067200)`)
	if err != nil {
		t.Fatalf("插入测试数据失败: %v", err)
	}

	if _, err := allocateDataPort(db, "ext"); err == nil {
		t.Fatal("外部 agent（-1）不应分配端口")
	}

	// zero 视为未分配：跳过已用的 42000，分配到 42001。
	p, err := allocateDataPort(db, "zero")
	if err != nil {
		t.Fatalf("data_port=0 应视为未分配并成功分配: %v", err)
	}
	if p != 42001 {
		t.Fatalf("应分配到 42001，实际 %d", p)
	}
	var stored sql.NullInt64
	if err := db.QueryRow(`SELECT data_port FROM agents WHERE name = ?`, "zero").Scan(&stored); err != nil {
		t.Fatalf("查询 zero 行失败: %v", err)
	}
	if !stored.Valid || stored.Int64 != 42001 {
		t.Fatalf("zero 的 data_port 应落库为 42001，实际 %#v", stored)
	}

	// 已有端口（>0）保持不变。
	p2, err := allocateDataPort(db, "used")
	if err != nil {
		t.Fatalf("已有端口应直接返回: %v", err)
	}
	if p2 != 42000 {
		t.Fatalf("used 应保持 42000，实际 %d", p2)
	}
}
