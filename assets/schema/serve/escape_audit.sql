-- 沙箱越狱锁审计，纯追加；session_id 空串 = 欢迎页（无会话）触发
-- 不引用 sessions / users 表：会话或用户删除后审计留存
CREATE TABLE IF NOT EXISTS escape_audit (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id     INTEGER NOT NULL DEFAULT 0,   -- 钥匙所属用户（锁态按用户，不按会话）
    session_id  TEXT NOT NULL DEFAULT '',     -- 触发时所在会话，可为空串（欢迎页 / 无会话）
    action      TEXT NOT NULL,                -- unlock / lock
    reason      TEXT NOT NULL DEFAULT '',     -- 仅 lock 有意义：user / invalid
    key_comment TEXT NOT NULL DEFAULT '',     -- botany-escape:uid=<uid>
    ts          INTEGER NOT NULL DEFAULT (unixepoch()),
    detail      TEXT
);

CREATE INDEX IF NOT EXISTS idx_escape_audit_user ON escape_audit(user_id, ts);
