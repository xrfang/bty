-- 房间：gateway 的属性。
CREATE TABLE IF NOT EXISTS rooms (
    id        TEXT PRIMARY KEY,           -- room 标识（uuid）
    name      TEXT NOT NULL,              -- 人可读名称
    memo      TEXT,                       -- 用途/讨论主题描述
    created   INTEGER NOT NULL DEFAULT (unixepoch())  -- 建房时间，unix 秒（UTC）
);
