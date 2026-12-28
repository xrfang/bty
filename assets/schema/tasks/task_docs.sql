-- 任务附加文档表：markdown 正文按篇存储，doc_id 为 UUID v7（时间有序，直接按其排序即创建顺序）
-- 无外键；任务终态清理时由 PurgeExpired 手动按 task_id 级联删除
CREATE TABLE IF NOT EXISTS task_docs (
    doc_id   TEXT PRIMARY KEY,                              -- UUID v7
    task_id  TEXT NOT NULL,                                 -- 所属任务
    title    TEXT NOT NULL,                                 -- 文档标题
    content  TEXT NOT NULL,                                 -- markdown 正文（全量覆盖写入，上限 64KB）
    created  INTEGER NOT NULL DEFAULT (unixepoch()),
    updated  INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE INDEX IF NOT EXISTS idx_task_docs_task ON task_docs(task_id);
