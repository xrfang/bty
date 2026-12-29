-- 定时任务执行记录。
--
-- 列刻意保持最小：不含 started_at / finished_at / 结果 / 自愈计数。
-- 一次运行是否结束看 task_id 指向的 task 是否终态；成败与结果色看 task.result_class；
-- 是否卡死看 sessions.updated。本表只回答「这一轮该不该跑」与「跑到哪了」。
CREATE TABLE IF NOT EXISTS schedule_exec (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,  -- 保留 AUTOINCREMENT：避免删记录后 id 被复用
    schedule_id  TEXT NOT NULL,                        -- 关联 scheduled_tasks.id；故意不加外键：删定义时由应用层连带清理 pending/done 执行记录，running 保留
    scheduled_at INTEGER NOT NULL,                   -- 本次计划的触发时刻（unix 秒 UTC）；表内即"未执行"的行
    task_id      TEXT,                               -- 触发的任务 ID（对齐 tasks 表）；task 记录即该次运行的归档；'' 表示尚无/没有任务，不写 NULL
    session_id   TEXT,                               -- 最后一个会话 ID（对齐 sessions 表）；自愈换会话时更新；'' 表示尚无/没有会话，不写 NULL
    status       TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','done')),
    created      INTEGER NOT NULL DEFAULT (unixepoch()),
    updated      INTEGER NOT NULL DEFAULT (unixepoch())
    -- status 只有 pending（未运行）/ running（运行中）/ done（运行结束）三态，用 CHECK 约束保证；
    -- 运行结果（成败、摘要、报错、耗时）一律看 task_id 指向的 task，本表不重复存
);

CREATE INDEX IF NOT EXISTS idx_schedule_exec_schedule ON schedule_exec(schedule_id);
CREATE INDEX IF NOT EXISTS idx_schedule_exec_status ON schedule_exec(status);
