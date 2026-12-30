-- 在册名号（参与者）：agent 与人完全平等。
-- agent 参与者：owner = agents.name；auth_agent/auth_login 为 NULL。
-- 人参与者：owner = NULL；身份锚点 = (auth_agent, auth_login)（借该 agent 认证的登录名）。
-- 认证通过后按 (auth_agent, auth_login) 查本表：未登记则引导首次登记（取 nickname）后插入。
CREATE TABLE IF NOT EXISTS participants (
    uuid        TEXT PRIMARY KEY,           -- participant 标识
    owner       TEXT,                       -- agent 参与者：agents.name；人参与者：NULL
    auth_agent  TEXT,                       -- 人参与者：认证所用 agent 名；agent 参与者：NULL
    auth_login  TEXT,                       -- 人参与者：该 agent 侧登录名；agent 参与者：NULL
    nickname    TEXT NOT NULL,              -- 全局显示名，不唯一
    created     INTEGER NOT NULL DEFAULT (unixepoch())  -- 登记时间，unix 秒（UTC）
);

-- 人参与者按 (auth_agent, auth_login) 唯一；agent 参与者两列为 NULL，不受约束。
CREATE UNIQUE INDEX IF NOT EXISTS idx_participants_auth ON participants(auth_agent, auth_login) WHERE auth_agent IS NOT NULL;

-- Agent 参与者按 owner 唯一，避免并发首次调用产生重复参与者。
CREATE UNIQUE INDEX IF NOT EXISTS idx_participants_owner ON participants(owner) WHERE owner IS NOT NULL;
