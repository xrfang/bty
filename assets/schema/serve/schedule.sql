-- 定时任务（闹钟式）定义与执行记录。
--
-- 时区约定（已定案，不再讨论）：一律使用当前运行机器的操作系统时区，不做每用户/每任务
-- 时区配置，不在代码里写死任何固定时区。需要定时库时 import _ "time/tzdata"——精简容器镜像
-- 常缺 /usr/share/zoneinfo，否则会静默退回 UTC。
-- 落库口径：时间列存 unix 秒（UTC）；本地时区只在两处体现——
-- 把用户输入的规则（time_of_day / once_at）换算成绝对时刻、以及界面展示。
--
-- 执行记录表 schedule_exec 的列刻意保持最小：不含 started_at / finished_at / 结果 / 自愈计数。
-- 一次运行是否结束看 task_id 指向的 task 是否终态；成败与结果色看 task.result_class；
-- 是否卡死看 sessions.updated。本表只回答「这一轮该不该跑」与「跑到哪了」。

CREATE TABLE IF NOT EXISTS scheduled_tasks (
    id               TEXT PRIMARY KEY,                -- UUID
    user_id          TEXT NOT NULL,                   -- 归属用户（对齐 users 表）
    is_public        INTEGER NOT NULL DEFAULT 0,      -- 可见性：0=私有，仅创建者可见（管理员只读）；1=公共，所有人可见，
                                                      -- 完成通知发全体；私有任务完成通知只发创建者
    enabled          INTEGER NOT NULL DEFAULT 1,      -- 闹钟开关：关闭不触发；重新启用后按计划重算下次触发时刻
    name             TEXT NOT NULL,                   -- 闹钟名
    prompt           TEXT NOT NULL,                   -- 需求描述（触发时写入 task description）
    model_id         INTEGER NOT NULL DEFAULT 0,      -- 创建时固化的模型（models.id，隐含供应商）：0 仅表示
                                                      -- 「未配置」这一异常/历史态，正常定义必有具体 id；
                                                      -- 模型被物理删除后 id 悬空，按失败处理
    model_params     TEXT NOT NULL DEFAULT '',        -- 创建时固化的模型参数 JSON（与 chat 页 composer 参数区一致）：
                                                      -- {"temperature":0.7,"reasoning":"medium"}；'' 表示未指定、按默认参数
    timeout_minutes  INTEGER NOT NULL DEFAULT 5,      -- 任务超时（分钟）
    repeat_type      TEXT NOT NULL CHECK (repeat_type IN ('once','hourly','daily','weekly','monthly')),
                                                     -- 最小执行周期为小时，不做分钟级
    repeat_every     TEXT,                           -- 按 repeat_type 解释的 CSV：
                                                     --   hourly : 'N'      每 N 小时，N 为 1..24 整数
                                                     --   weekly : '1,3,5'  星期几，1=周一 … 7=周日，可多选
                                                     --   monthly: '1,15'   每月几号，1..31，可多选；
                                                     --                     选中日期当月不存在时取当月最后一天
                                                     --   daily / once: NULL（不使用）
    time_of_day      TEXT,                           -- 'HH:MM'，daily/weekly/monthly 用；按本地时区解释
    once_at          INTEGER,                        -- once 用的一次性触发时刻（unix 秒 UTC，按本地时区输入/展示）
    created          INTEGER NOT NULL DEFAULT (unixepoch()),
    updated          INTEGER NOT NULL DEFAULT (unixepoch())
    -- 一次性定义不长期保留：once_at 过宽限期（24h）后由 GC 自动删除，连带其名下
    -- 全部执行记录；周期定义（hourly/daily/weekly/monthly）只能手工删除，GC 一律不碰
);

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

CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_user ON scheduled_tasks(user_id);
CREATE INDEX IF NOT EXISTS idx_schedule_exec_schedule ON schedule_exec(schedule_id);
CREATE INDEX IF NOT EXISTS idx_schedule_exec_status ON schedule_exec(status);
