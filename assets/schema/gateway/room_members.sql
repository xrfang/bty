-- 房间成员关系：room ↔ participant。
CREATE TABLE IF NOT EXISTS room_members (
    room_id          TEXT NOT NULL,       -- rooms.id
    participant_uuid TEXT NOT NULL,       -- participants.uuid
    joined           INTEGER NOT NULL DEFAULT (unixepoch()),  -- 入房时间，unix 秒（UTC）
    PRIMARY KEY (room_id, participant_uuid)
);

CREATE INDEX IF NOT EXISTS idx_room_members_participant ON room_members(participant_uuid);
