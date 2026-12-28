-- Agent 注册表（Gateway 子命令使用）
-- 记录已注册 Agent 及其 Key Hash；Agent 可重复注册，重复注册会覆盖 key_hash，旧 key 立即失效。
CREATE TABLE IF NOT EXISTS agents (
    name      TEXT PRIMARY KEY,           -- Agent 唯一标识，由 Agent 端生成并持久化
    key_hash  TEXT NOT NULL,              -- SHA-256(api_key) hex
    data_port INTEGER,                    -- 数据面端口（首次注册时分配，固定不变；NULL=未分配）
    version   TEXT,                       -- agent 自报版本号（/conn 握手时上报，如 V856.41cc8f8）
    created   INTEGER NOT NULL DEFAULT (unixepoch()),  -- 注册时间，unix 秒（UTC）
    updated   INTEGER NOT NULL DEFAULT (unixepoch())   -- 最近更新时间，unix 秒（UTC）
);

CREATE INDEX IF NOT EXISTS idx_agents_key_hash ON agents(key_hash);
