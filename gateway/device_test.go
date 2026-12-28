package gateway

import (
	"testing"
	"time"
)

// TestDeviceBindOverwritesIdentity 验证 gateway 侧登录即改写同一行 identity：
// 同一浏览器换用户登录后，旧身份立即失效。
func TestDeviceBindOverwritesIdentity(t *testing.T) {
	newTestDeviceDB(t)

	uuid := bindDevice("", marshalIdentity(&deviceIdentity{
		Agents: map[string]string{"agent1": "7"},
	}))
	identity := loadDeviceIdentity(uuid)
	if identity == nil {
		t.Fatal("device 行应存在")
	}
	if got := identity.agentUID("agent1"); got != "7" {
		t.Fatalf("agent1 uid=%q，期望 7", got)
	}

	// 换用户登录：就地改写同一行
	identity.Agents["agent1"] = "9"
	bindDevice(uuid, marshalIdentity(identity))
	again := loadDeviceIdentity(uuid)
	if got := again.agentUID("agent1"); got != "9" {
		t.Fatalf("改写后 agent1 uid=%q，期望 9（旧身份应立即失效）", got)
	}
	if again.agentUID("agent2") != "" {
		t.Fatal("未登录的 agent 应无身份")
	}
	t.Log("✓ gateway 侧换用户登录即改写 identity")
}

// TestDeviceAdminGrant 验证管理员授权写在 device 表里，过期即失效。
func TestDeviceAdminGrant(t *testing.T) {
	newTestDeviceDB(t)

	uuid := bindDevice("", marshalIdentity(&deviceIdentity{
		AdminUntil: time.Now().Add(time.Hour).Unix(),
	}))
	if !loadDeviceIdentity(uuid).isAdmin(time.Now()) {
		t.Fatal("未过期应视为管理员")
	}
	if loadDeviceIdentity(uuid).isAdmin(time.Now().Add(2 * time.Hour)) {
		t.Fatal("过期后不应视为管理员")
	}
	t.Log("✓ 管理员授权过期即失效")
}

// TestDeviceLogoutRemovesRow 验证登出删行。
func TestDeviceLogoutRemovesRow(t *testing.T) {
	newTestDeviceDB(t)

	uuid := bindDevice("", marshalIdentity(&deviceIdentity{
		Agents: map[string]string{"agent1": "7"},
	}))
	unbindDevice(uuid)
	if loadDeviceIdentity(uuid) != nil {
		t.Fatal("登出后 device 行应被删除")
	}
	t.Log("✓ 登出删行")
}
