# 装载正文走 idx + 切换点重建：KV cache 收益与时序契约

`skill_load` / `pref_load` 装载正文时**不直接改系统提示词**，只把 `kind:name` 追加到会话级 `pref_skill.idx`（正文随工具响应返回，本回合立即可读）；正文区 `pref_skill.ctx` 留到任务切换点统一重建，再由 sysAug 注入。

## 为什么这样切

- 系统提示词前缀必须稳定才能命中 KV cache。装载发生在回合中途，若此刻把正文拼进系统提示词，前缀随每次装载变化，整段缓存作废。
- idx 只有 `kind:name`（短、稳定、按时间序追加），写它不碰系统提示词；正文从权威源（pref 走 DB、skill 走 FS）在切换点重取，天然拿到最新内容，也不信 idx 里可能过时的正文。

## 时序契约（不可颠倒）

1. load 成功：正文随工具返回 + `appendIdxEntry` 写 idx（写失败 fail fast 返回 internal，不回落）。
2. 切换点一 `task_next_step` 调 `client.Redirect`：**成功**后置 `toolCallAccum.needRebuild`；失败不置位（切换没发生就不重建）。
3. 切换点二 `task_update(done/abandoned)` 终态收尾：本回合 Emit 正常返回后 `aux_chat.go` 落盘终态 system（成为新压缩点）。此处**直接** `rebuildLoadCtx` 刷新 ctx——因为 `acc` 每回合新建，`needRebuild` 无法跨回合生效，不能靠「下一轮再重建」补救（否则含正文的 tool 响应落在新压缩点之前被裁掉，正文静默丢失）。
4. 下一次请求组装：`SetSystemPromptAugmenter` 闭包开头 `consumeRebuild()` 取走并清位；置位则先 `rebuildLoadCtx`（读 idx → 按 kind+name 去重保首次顺序 → 从权威源重取正文覆盖写 ctx），再 `renderLoadedCtx` 读新 ctx 注入末尾「已装载 skill / pref 正文」区。
5. 重建失败：chatlog + 系统提示词追加显式告警段，不静默降级（空串会让清单的「正文已在本提示词」变成空头承诺）。

## 关键约束

- 时点在整批工具结束后的下一轮请求组装，天然覆盖同批全部 idx 写入；静态 `prompt.ctx` 按会话冻结，不能当注入通道，正文只能走 sysAug。
- 只用现有 `SetToolCallCallback` / `SetSystemPromptAugmenter` 与 bty 自有状态（accum 的标志位），不改 openai 库。
- idx 与 ctx 同目录（`<userDataDir>/<sid>/`），共用 `loadCtxMu` 防并发写；idx 坏行跳过并记日志，读错误（非 NotExist）直接炸。
- 重建取的是权威源（pref 走 DB、skill 走 FS）的**最新正文**，不是装载时的快照——条目体可变，非快照语义。
