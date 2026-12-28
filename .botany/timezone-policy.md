# 时区策略（服务器时区 + 内嵌 tzdata）

用户的既定决策（讨论定时任务 schema 时逐轮收敛出的结论）：

- **唯一时区 = bty 所在计算机当前设置的时区**（操作系统的时区），用于两件事：把用户输入的墙钟规则（`HH:MM`、一次性触发时刻）换算成绝对时刻；在界面上展示"下次触发时间"。不写死任何固定时区。
- **不做每用户 / 每任务时区配置**。唯一的实用场景是"agent 装在上海、人出差在美国想看当地时间"，概率极低（agent 一般跑在用户本机或局域网机器上），砍掉，将来真有需要再加。
- **用 `import _ "time/tzdata"` 内嵌 IANA 时区库**，已落在 `main.go` 的 import 块（bty 是单二进制，根包 import 覆盖 install / serve / gateway 全部形态）。目的：系统缺 `/usr/share/zoneinfo` 时不静默退回 UTC。用户否掉了"安装期检查 + 报错退出"方案——宁可消灭边角情形，也不要为检测它加分支。源码简洁是硬判据，二进制 +407 KB 可接受。
- 落库口径与项目其它表一致：时间戳列 `CURRENT_TIMESTAMP`（SQLite 实际存 UTC）；本地时区只在"规则换算"和"界面展示"两处出现。不要同一张表混用 `datetime('now','localtime')`。

## 实现时必踩的两个坑

- **Go 拿不到时区名**：`initLocal()` 读 `/etc/localtime` 后强制把名字设为 `Local`，所以 `time.Local.String()` 返回 `"Local"` 而不是 `"Asia/Shanghai"`。要在界面显示可读时区，需自己补：`TZ` 环境变量非空就用它；否则 `readlink /etc/localtime` 取路径 basename；都拿不到就显示 "Local"+偏移。偏移用 `time.Now().Format("-07:00")` 或 `Zone()` 缩写。
- **解析失败会静默成 UTC**：`/etc/localtime` 是指向 zoneinfo 的符号链接且 zoneinfo 被删（断链）、又没有 `TZ` 时，"名字"和"规则"一起丢失，Go 直接退回 UTC，此时内嵌 tzdata 也救不了（它只能按名字查表）。标准 Linux 发行版不触发此情形。
- 内嵌数据版本随 Go 版本走，某国改夏令时法令后需用新版 Go 重新编译——可接受代价。
