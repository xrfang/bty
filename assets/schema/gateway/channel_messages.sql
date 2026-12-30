-- 频道消息：channel 内单调序号 + 内容（gateway 原样存原样给）。
-- 无 last_seq：channel 内最大序号从本表现算。
CREATE TABLE IF NOT EXISTS channel_messages (
    channel_id TEXT NOT NULL,             -- channels.id
    seq        INTEGER NOT NULL,          -- channel 内单调序号（#N@channel，从 1 起）
    uuid       TEXT NOT NULL,             -- 客户端生成的 uuidv4，全宇宙唯一
    sender     TEXT NOT NULL,             -- 发言 participant uuid
    content    TEXT NOT NULL,             -- 消息内容（原样存）
    created    INTEGER NOT NULL DEFAULT (unixepoch()),  -- 发言时间，unix 秒（UTC）
    PRIMARY KEY (channel_id, seq)
);

-- uuid 全宇宙唯一（跨频道也不允许重复），用于客户端幂等去重。
CREATE UNIQUE INDEX IF NOT EXISTS idx_channel_messages_uuid ON channel_messages(uuid);
