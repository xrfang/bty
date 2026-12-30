-- 消息的结构化提及关系：一条消息提及了哪些参与者。
-- 主键天然去重（同一消息重复 @ 同一人只留一行）。
CREATE TABLE IF NOT EXISTS message_mentions (
    channel_id       TEXT NOT NULL,       -- channels.id
    seq              INTEGER NOT NULL,    -- channel_messages.seq
    participant_uuid TEXT NOT NULL,       -- 被提及的 participants.uuid
    PRIMARY KEY (channel_id, seq, participant_uuid)
);

-- 按被提及者查询。
CREATE INDEX IF NOT EXISTS idx_message_mentions_participant ON message_mentions(participant_uuid);
