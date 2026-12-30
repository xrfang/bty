-- 频道成员关系：channel ↔ participant。
CREATE TABLE IF NOT EXISTS channel_members (
    channel_id       TEXT NOT NULL,       -- channels.id
    participant_uuid TEXT NOT NULL,       -- participants.uuid
    joined           INTEGER NOT NULL DEFAULT (unixepoch()),  -- 入频道时间，unix 秒（UTC）
    PRIMARY KEY (channel_id, participant_uuid)
);

CREATE INDEX IF NOT EXISTS idx_channel_members_participant ON channel_members(participant_uuid);
