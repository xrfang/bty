-- 频道消息：channel 内单调序号 + 内容（gateway 原样存原样给）。
-- 无 last_seq：channel 内最大序号从本表现算。
CREATE TABLE IF NOT EXISTS channel_messages (
    channel_id TEXT NOT NULL,             -- channels.id
    seq        INTEGER NOT NULL,          -- channel 内单调序号（#N@channel，从 1 起）
    sender     TEXT NOT NULL,             -- 发言 participant uuid
    content    TEXT NOT NULL,             -- 消息内容（原样存）
    created    INTEGER NOT NULL DEFAULT (unixepoch()),  -- 发言时间，unix 秒（UTC）
    PRIMARY KEY (channel_id, seq)
);
