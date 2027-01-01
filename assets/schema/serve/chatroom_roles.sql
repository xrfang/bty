-- 聊天室角色（serve 侧配置表）。
--
-- id 为 serve 本地生成的 uuid v4，同时就是 gateway participant 的 uuid（一一对应）。
-- 角色内容（nickname/model/prompt 等）由 serve 维护，同步器只把 {id, nickname}
-- 推给 gateway；enabled 是纯 serve 侧开关，不同步 gateway。
CREATE TABLE IF NOT EXISTS chatroom_roles (
    id           TEXT PRIMARY KEY,                -- uuid v4 = gateway participant uuid
    owner_uid    INTEGER NOT NULL,                -- 创建者 users.id
    nickname     TEXT NOT NULL,                   -- 角色昵称（同步给 gateway）
    description  TEXT NOT NULL DEFAULT '',        -- 角色描述
    model_vendor TEXT NOT NULL,                   -- 模型供应商标识（vendors.name）
    model_name   TEXT NOT NULL,                   -- 模型名（models.name）
    temperature  REAL NOT NULL,                   -- 采样温度（界面必传）
    reasoning    TEXT NOT NULL,                   -- 推理档位（界面必传）
    prompt       TEXT NOT NULL DEFAULT '',        -- 系统提示词
    enabled      INTEGER NOT NULL DEFAULT 1,      -- 启停开关（纯 serve 侧，不同步 gateway）
    created      INTEGER NOT NULL DEFAULT (unixepoch()),
    updated      INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE INDEX IF NOT EXISTS idx_chatroom_roles_owner ON chatroom_roles(owner_uid);
