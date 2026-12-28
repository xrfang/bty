package gateway

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.xrfang.cn/hap/v2"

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
