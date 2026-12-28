-- 制品表（升级分发）：gateway 上传即解析，每 (version, arch) 唯一。
-- blob 为完整二进制；sha256 由 gateway 自算，作为下载方校验的信任锚。
CREATE TABLE IF NOT EXISTS artifacts (
    version   TEXT NOT NULL,              -- 内嵌版本号（如 V856.41cc8f8）
    arch      TEXT NOT NULL,              -- 目标架构（x86_64 / arm64）
    sha256    TEXT NOT NULL,              -- 制品 SHA-256 hex
    blob      BLOB NOT NULL,
    created   INTEGER NOT NULL,           -- 上传时间，unix 秒（由 Go 传入）
    UNIQUE(version, arch)
);
