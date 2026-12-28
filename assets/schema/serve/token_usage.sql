-- Token 用量表
CREATE TABLE IF NOT EXISTS token_usage (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id        TEXT NOT NULL,       -- 不引用 sessions 表，session 清理后 usage 留存
    vendor            TEXT,                -- 快照字符串，不引用 vendors 表
    model             TEXT,                -- 快照字符串，不引用 models 表
    prompt_tokens     INTEGER NOT NULL DEFAULT 0,
    cached_tokens     INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    reasoning_tokens  INTEGER NOT NULL DEFAULT 0,
    unix_secs         INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_token_usage_session ON token_usage(session_id);
CREATE INDEX IF NOT EXISTS idx_token_usage_time ON token_usage(unix_secs);
CREATE UNIQUE INDEX IF NOT EXISTS idx_token_usage_dedup ON token_usage(session_id, unix_secs);
