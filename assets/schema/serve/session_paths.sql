-- session 拥有的可访问路径列表（"文件抽屉"的实现表）
-- path 不可编辑：由应用层控制格式与存在性；writable / is_home 由应用层 UPDATE
CREATE TABLE IF NOT EXISTS session_paths (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    path        TEXT NOT NULL,
    writable    INTEGER NOT NULL DEFAULT 0,
    is_home     INTEGER NOT NULL DEFAULT 0,
    created     INTEGER NOT NULL DEFAULT (unixepoch()),

    UNIQUE(session_id, path)
);

CREATE INDEX IF NOT EXISTS idx_session_paths_session
    ON session_paths(session_id);

-- 一 session 至多一个 project home
CREATE UNIQUE INDEX IF NOT EXISTS idx_session_paths_home
    ON session_paths(session_id) WHERE is_home = 1;

-- writable=写权限，is_home=项目目录指针，二者独立
-- 旧库无 writable 列时：ALTER TABLE session_paths ADD COLUMN writable INTEGER NOT NULL DEFAULT 0;
-- 再 UPDATE session_paths SET writable=is_home（旧库 is_home=1 即可写）
