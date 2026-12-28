-- 任务步骤表：TaskStep 拍平存储，parent_step 嵌套 + position 兄弟顺序
CREATE TABLE IF NOT EXISTS task_steps (
    step_id      TEXT PRIMARY KEY,                             -- UUID
    task_id      TEXT NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    parent_step  TEXT REFERENCES task_steps(step_id) ON DELETE CASCADE,  -- NULL=顶层
    position     INTEGER NOT NULL,                             -- 兄弟顺序
    title        TEXT NOT NULL,
    description  TEXT NOT NULL,
    constraints  TEXT NOT NULL DEFAULT '',
    status       INTEGER NOT NULL CHECK (status IN (0, 1, 2, 3, 4)),  -- 0未执行/1执行中/2成功/3失败/4废弃（未执行）
    result       TEXT,                                         -- 失败/废弃原因、完成摘要
    created      INTEGER NOT NULL DEFAULT (unixepoch()),
    updated      INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE INDEX IF NOT EXISTS idx_task_steps_task ON task_steps(task_id);
CREATE INDEX IF NOT EXISTS idx_task_steps_parent ON task_steps(parent_step);
