# 跨 session 重复立项防范

立项前必须先 `task_list`（按 workdir）检查是否已有同目标的任务（含 planning/onhold 状态的遗留任务）。曾发生：上一 session 写完计划等"执行"时中断，任务遗留 planning；下一 session 未检查就重复立项或直接绕过任务执行，导致孤儿任务堆积。开工前先查、复用已有任务，不要新建。
