-- 全局配置表（key=value 风格）
CREATE TABLE IF NOT EXISTS config (
    key      TEXT PRIMARY KEY,
    val      TEXT NOT NULL,
    usage    TEXT NOT NULL DEFAULT '',
    redacted INTEGER NOT NULL DEFAULT 0,
    is_multi INTEGER NOT NULL DEFAULT 0,
    disabled INTEGER NOT NULL DEFAULT 0
);
