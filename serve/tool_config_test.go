package serve

import (
	"testing"

	"go.xrfang.cn/agentic/tools"
	"go.xrfang.cn/dbop/v2"
)

// TestEnsureToolConfigs 验证 ensureToolConfigs 为每个可配置工具的每个配置项在
// config 表建行（val 初值空），且已存在的行不被覆盖。
func TestEnsureToolConfigs(t *testing.T) {
	loadConfig(19992, t.TempDir())
	db := cf.DB()
	provs := tools.Providers()
	if len(provs) == 0 {
		t.Fatal("tools.Providers() 为空，无可配置工具")
	}
	for _, p := range provs {
		for _, it := range p.Items {
			var val string
			if err := db.QueryRow("SELECT val FROM config WHERE key=?", it.Key).Scan(&val); err != nil {
				t.Fatalf("配置项 %q 未建行: %v", it.Key, err)
			}
			if val != "" {
				t.Fatalf("配置项 %q 初值应为空，实际 %q", it.Key, val)
			}
		}
	}
	// 已存在不覆盖：写入值后重新 ensure，应保留
	key := provs[0].Items[0].Key
	dbop.Exec(db, "UPDATE config SET val='keep' WHERE key=?", key)
	ensureToolConfigs(db)
	var val string
	db.QueryRow("SELECT val FROM config WHERE key=?", key).Scan(&val)
	if val != "keep" {
		t.Fatalf("ensureToolConfigs 不应覆盖已存在值，实际 %q", val)
	}
}

// TestProviderTools 验证 providerTools 按 config 值决定挂载：空值跳过、填值挂载。
func TestProviderTools(t *testing.T) {
	loadConfig(19993, t.TempDir())
	db := cf.DB()
	for _, p := range tools.Providers() {
		for _, it := range p.Items {
			dbop.Exec(db, "UPDATE config SET val='' WHERE key=?", it.Key)
		}
	}
	if got := providerTools(); len(got) != 0 {
		t.Fatalf("未配置任何 key 时不应挂载工具，实际 %d 个", len(got))
	}
	key := tools.Providers()[0].Items[0].Key
	dbop.Exec(db, "UPDATE config SET val='sk-test' WHERE key=?", key)
	if got := providerTools(); len(got) != 1 {
		t.Fatalf("配置一个 provider 后应挂载 1 个工具，实际 %d 个", len(got))
	}
}
