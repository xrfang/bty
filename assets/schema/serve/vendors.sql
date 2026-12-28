-- LLM 服务商表（含 API Key）
-- owner_uid + name + charge_by 联合唯一：同一用户下按不同计费方式可创建多条记录；owner_uid=0 表示全局供应商
-- 唯一性用显式唯一索引表达而非表内 UNIQUE 约束：变更唯一键时无需重建表（SQLite 的 UNIQUE 约束只能靠建表语句声明）
CREATE TABLE IF NOT EXISTS vendors (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_uid INTEGER NOT NULL DEFAULT 0,
    name      TEXT NOT NULL,
    base_url  TEXT NOT NULL,
    api_key   TEXT NOT NULL,
    charge_by TEXT NOT NULL CHECK(charge_by IN ('token', 'quota')),
    extra_hdr TEXT NOT NULL DEFAULT '{}', -- JSON 序列化的 map[string]string；空对象即无自定义 header
    is_active INTEGER NOT NULL DEFAULT 1,
    created   INTEGER NOT NULL DEFAULT (unixepoch()),
    updated   INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_vendors_owner_charge ON vendors(owner_uid, name, charge_by);
CREATE INDEX IF NOT EXISTS idx_vendors_active ON vendors(is_active);
