-- 任务表（任务拆解机制核心表；独立 tasks.db，与主库 botany.db 平级）
-- 归属由 sync_key 承担：有 git remote 项目用规范化 host[:port]/repo#branch；无 git 用 workdir 规范化绝对路径
-- 终态清理：status IN ('done','abandoned') 且 updated 超 TTL
CREATE TABLE IF NOT EXISTS tasks (
    task_id       TEXT PRIMARY KEY,                              -- UUID
    sync_key      TEXT NOT NULL,                                 -- 归属+同步路由（NOT NULL，无 git 用规范化绝对路径）
    title         TEXT NOT NULL,                                 -- 锁死：目标层，执行期不可改
    workdir       TEXT NOT NULL DEFAULT '',                      -- 项目工作目录绝对路径（task_projects 按归属返回给 LLM）
    description   TEXT NOT NULL,                                 -- 锁死：目标+终态（隐含验收）
    constraints   TEXT NOT NULL DEFAULT '',                      -- 锁死：规则+禁止项
    status        TEXT NOT NULL CHECK (status IN ('planning','running','done','onhold','abandoned')),
    auto_advance  INTEGER NOT NULL DEFAULT 0,                    -- 推进方式：1=计划写完立即推进（步骤间不停），0=每步停下等用户
    pinned        INTEGER NOT NULL DEFAULT 0,                    -- 订住：1=订住，终态不隐藏不清理
    sched_id      TEXT NOT NULL DEFAULT '',                     -- 来源定时任务定义 ID（''=普通任务）；清理级联依据
    system        INTEGER NOT NULL DEFAULT 0,                   -- 程序生成的系统任务（当前仅升级迁移任务）：task 包内部据此跳过会话目录对齐并拒绝改计划；task_new 恒为 0，不对 LLM 开放
    result_class  TEXT NOT NULL DEFAULT '',                     -- 执行结果色：'sched-green'/'sched-yellow'/'sched-red'；''=未走到通知步骤（按实心红展示）
    status_reason TEXT,                                          -- onhold/abandoned 原因
    created       INTEGER NOT NULL DEFAULT (unixepoch()),
    tool_calls    TEXT NOT NULL DEFAULT '[]',                   -- 任务级沉淀：去重后的工具目标（文件路径/sandbox 命令）JSON 数组
    updated       INTEGER NOT NULL DEFAULT (unixepoch())           -- 终态清理锚点
);

CREATE INDEX IF NOT EXISTS idx_tasks_sync_key ON tasks(sync_key);
CREATE INDEX IF NOT EXISTS idx_tasks_cleanup ON tasks(status, updated);
CREATE INDEX IF NOT EXISTS idx_tasks_sched_id ON tasks(sched_id);  -- 调度器清理/轮询按来源定义过滤
