-- 归档索引库 backup_index.db（独立库，与 botany.db / tasks.db 平级）：按日期汇总
-- 纯缓存：文件系统是唯一事实源，任意结构不符一律删库重建，不阻断启动
-- 不变式：某天一旦打包（packed=1）内容永不再变
CREATE TABLE IF NOT EXISTS dates (
    user    TEXT NOT NULL,                 -- 用户 login
    date    INTEGER NOT NULL,              -- 本地时区的 yyyymmdd 整数（与目录名 <YYYY-MM-DD> 互转）
    size    INTEGER NOT NULL DEFAULT 0,    -- 该日字节数：packed=1 时为 tar.gz 文件大小，packed=0 时为目录内文件字节累加
    packed  INTEGER NOT NULL DEFAULT 0,    -- 0=目录未打包，1=已打包（置 1 后不再变化）
    PRIMARY KEY(user, date)
);
