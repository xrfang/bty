-- pref: 按用户隔离的偏好条目（全量入 DB，权威用户数据，行级 CRUD）。
-- login: 归属用户登录名；'' 表示全局行。
-- title 为空的行是墓碑：本人已删除该条目（共享池有同名时留空壳压制合并视图，
-- 否则直接删行）。空 title 由删除独占，savePref 拒绝空 title，界面上不存在"隐藏"概念。
CREATE TABLE IF NOT EXISTS pref (
    login    TEXT    NOT NULL DEFAULT '',
    name     TEXT    NOT NULL,
    title    TEXT    NOT NULL DEFAULT '',
    body     TEXT    NOT NULL,
    usage    INTEGER NOT NULL DEFAULT 0,
    rank     INTEGER NOT NULL DEFAULT 0,
    updated  INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (login, name)
);
