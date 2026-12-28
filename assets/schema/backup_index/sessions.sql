-- 归档索引库 backup_index.db：按会话索引（标题 + 所属日期）
-- 纯缓存：文件系统是唯一事实源，任意结构不符一律删库重建，不阻断启动
-- 不变式：某天一旦打包（packed=1）内容永不再变，故此表行随归档日一并删除
CREATE TABLE IF NOT EXISTS sessions (
    id     TEXT NOT NULL COLLATE BINARY PRIMARY KEY,  -- 会话 UUID
    user   TEXT NOT NULL,                             -- 用户 login
    date   INTEGER NOT NULL,                          -- 本地时区的 yyyymmdd 整数（与目录名 <YYYY-MM-DD> 互转）
    title  TEXT NOT NULL DEFAULT ''                   -- 会话标题（运行时状态，可空）
);

CREATE INDEX IF NOT EXISTS idx_sessions_user_date
    ON sessions(user, date);
