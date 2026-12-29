-- 定时任务（闹钟式）定义。
--
-- 时区约定（已定案，不再讨论）：一律使用当前运行机器的操作系统时区，不做每用户/每任务
-- 时区配置，不在代码里写死任何固定时区。需要定时库时 import _ "time/tzdata"——精简容器镜像
-- 常缺 /usr/share/zoneinfo，否则会静默退回 UTC。
-- 落库口径：时间列存 unix 秒（UTC）；本地时区只在两处体现——
-- 把用户输入的规则（time_of_day / once_at）换算成绝对时刻、以及界面展示。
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
    repeat_every     TEXT,                           -- 按 repeat_type 解释的 CSV："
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

CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_user ON scheduled_tasks(user_id);
