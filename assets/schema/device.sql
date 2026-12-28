-- 设备身份表：浏览器 uuid → 身份映射。
-- uuid 由服务端生成并种进 device cookie，本身不含身份信息；
-- 身份真相在此表。登录时新建一行（uuid 不轮换，旧行保留）。
-- identity 为 TEXT：agent 存 uid 的十进制字符串，gateway 存 admin 标识 JSON。
-- issued 为签发时间（unix 秒）；used 为最后被携带时间（unix 秒），
-- 过期判定走 used 滑动窗口（携带即刷新），无独立 expire 列。
CREATE TABLE IF NOT EXISTS device (
    uuid     TEXT PRIMARY KEY,
    identity TEXT NOT NULL,
    issued   INTEGER NOT NULL,
    used     INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_device_identity ON device(identity);
