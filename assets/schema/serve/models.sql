-- 模型表（属于某个 vendor）
CREATE TABLE IF NOT EXISTS models (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    vendor_id    INTEGER NOT NULL REFERENCES vendors(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    image        INTEGER DEFAULT 0,
    thinking     INTEGER DEFAULT 0,
    dialect      TEXT DEFAULT '',            -- 参数方言映射（JSON：{reasoning: {medium: high, ...}, ...}）
    context_size INTEGER DEFAULT 0,          -- 上下文大小（token 数），0 表示未知
    is_active    INTEGER DEFAULT 1,
    price_input  REAL NOT NULL DEFAULT 0,    -- 每百万 token 输入价格（元）
    price_cached REAL NOT NULL DEFAULT 0,    -- 每百万 token 缓存命中价格（元）
    price_output REAL NOT NULL DEFAULT 0,    -- 每百万 token 输出价格（元）
    created      INTEGER NOT NULL DEFAULT (unixepoch()),
    updated      INTEGER NOT NULL DEFAULT (unixepoch()),

    UNIQUE(vendor_id, name)
);

CREATE INDEX IF NOT EXISTS idx_models_vendor ON models(vendor_id);
CREATE INDEX IF NOT EXISTS idx_models_active ON models(is_active);
