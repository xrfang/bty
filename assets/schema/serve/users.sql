-- 用户表
CREATE TABLE IF NOT EXISTS users (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    login    TEXT NOT NULL UNIQUE,
    passwd   TEXT NOT NULL,   -- bcrypt hash
    admin    INTEGER DEFAULT 0,
    name     TEXT NOT NULL DEFAULT '',
    -- 允许使用的模型 id 列表（JSON 数组，如 [1,3]）；空串 = 不限制（全部 active 模型可用）
    models   TEXT NOT NULL DEFAULT '',
    created  INTEGER NOT NULL DEFAULT (unixepoch()),
    updated  INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE INDEX IF NOT EXISTS idx_users_login ON users(login);
