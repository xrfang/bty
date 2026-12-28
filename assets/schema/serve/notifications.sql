-- 通知表：发布时按用户 fan-out，每用户一行，(ident, target) 唯一定位一条通知
-- ident: 业务消息 ID，由发布方给定；未指定时后端生成 UUID（一次性消息）
-- target: 归属用户 id，永远非空
-- level: 2=重要（banner 展示，确认后降为 1）, 1=普通（仅通知中心列表）
-- class: 消息风格/类别，纯展示属性，不参与任何键语义
CREATE TABLE IF NOT EXISTS notifications (
    ident    TEXT NOT NULL,
    target   INTEGER NOT NULL,
    head     TEXT NOT NULL,
    body     TEXT NOT NULL DEFAULT '',
    level    INTEGER NOT NULL DEFAULT 1,
    class    TEXT NOT NULL DEFAULT '',
    created  INTEGER NOT NULL DEFAULT (unixepoch()),
    expires  INTEGER,
    PRIMARY KEY (ident, target)
);

CREATE INDEX IF NOT EXISTS idx_notifications_target ON notifications(target);
CREATE INDEX IF NOT EXISTS idx_notifications_expires ON notifications(expires);
