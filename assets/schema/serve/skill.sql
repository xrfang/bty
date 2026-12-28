-- skill: skill 索引表（FS 派生缓存，可整表重建）。
-- 正文（SKILL.md 及 scripts/references/assets 子目录）存文件系统，
-- 目录固定为 <skills_root>/<scope>/<name>/；scope='' 为全局 skill，
-- 否则为项目 workdir 快照。
CREATE TABLE IF NOT EXISTS skill (
    scope        TEXT    NOT NULL DEFAULT '',
    name         TEXT    NOT NULL,
    description  TEXT    NOT NULL DEFAULT '',
    usage        INTEGER NOT NULL DEFAULT 0,
    rank         INTEGER NOT NULL DEFAULT 0,
    updated      INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (scope, name)
);
