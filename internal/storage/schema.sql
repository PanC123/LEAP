-- Artifactory Benchmark 的 SQLite 表结构（架构文档 §7）。
-- PRAGMA 语句在 db.go 中通过 DSN 设置，此处只保留建表 DDL。

-- ============ 基础 ============
CREATE TABLE IF NOT EXISTS schema_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS setting (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
-- setting 预置键：
--   ramp_seconds           默认 30
--   sample_retention_hours 默认 48
--   report_interval_ms     默认 1000
--   session_ttl_hours      默认 12
--   stop_timeout_seconds   默认 30
--   offline_timeout_seconds 默认 15

-- ============ slave 注册 ============
CREATE TABLE IF NOT EXISTS slave (
    id                  TEXT PRIMARY KEY,
    label               TEXT NOT NULL DEFAULT '',
    hostname            TEXT NOT NULL DEFAULT '',
    name                TEXT NOT NULL DEFAULT '',            -- 用户自定义名称（图表图例用）
    os                  TEXT NOT NULL DEFAULT '',
    arch                TEXT NOT NULL DEFAULT '',
    role                TEXT NOT NULL DEFAULT 'worker',      -- worker|monitor
    state               TEXT NOT NULL DEFAULT 'pending',     -- pending|trusted|revoked
    token_hash          TEXT NOT NULL UNIQUE,                -- SHA-256(专属 token)，不存明文
    weight              INTEGER NOT NULL DEFAULT 1,
    bandwidth_limit_bps INTEGER NOT NULL DEFAULT 0,          -- 0=不限
    disk_watermark      REAL    NOT NULL DEFAULT 0.90,
    cpu_cores           INTEGER NOT NULL DEFAULT 0,
    mem_total_bytes     INTEGER NOT NULL DEFAULT 0,
    agent_version       TEXT NOT NULL DEFAULT '',
    first_seen_at       TIMESTAMP NOT NULL,
    last_seen_at        TIMESTAMP NOT NULL,
    trusted_at          TIMESTAMP,
    revoked_at          TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_slave_state ON slave(state);

CREATE TABLE IF NOT EXISTS bootstrap_token (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    token_hash TEXT NOT NULL UNIQUE,
    created_at TIMESTAMP NOT NULL,
    revoked_at TIMESTAMP
);

-- ============ 凭据（密文）============
CREATE TABLE IF NOT EXISTS credential (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    kind         TEXT NOT NULL,                 -- basic|apikey|token
    username     TEXT NOT NULL DEFAULT '',
    secret_ct    BLOB,                          -- AES-256-GCM 密文（用 DEK 加密）
    secret_nonce BLOB NOT NULL DEFAULT x'',     -- 12 字节 GCM nonce
    created_at   TIMESTAMP NOT NULL,
    updated_at   TIMESTAMP NOT NULL
);

-- 数据加密密钥（信封加密）：DEK 用管理密码派生的 KEK 加密存放
CREATE TABLE IF NOT EXISTS keyring (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    dek_nonce  BLOB NOT NULL,
    dek_ct     BLOB NOT NULL,
    created_at TIMESTAMP NOT NULL
);

-- ============ 目标配置 ============
CREATE TABLE IF NOT EXISTS target (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    base_url      TEXT NOT NULL,                 -- https://host:8082
    repo_path     TEXT NOT NULL DEFAULT '',      -- example-repo-local
    credential_id TEXT REFERENCES credential(id) ON DELETE SET NULL,
    created_at    TIMESTAMP NOT NULL,
    updated_at    TIMESTAMP NOT NULL
);

-- ============ 任务 ============
CREATE TABLE IF NOT EXISTS task (
    id                    TEXT PRIMARY KEY,
    name                  TEXT NOT NULL,
    kind                  TEXT NOT NULL,   -- generic_upload|generic_download|generic_mixed|http_probe|baseline
    status                TEXT NOT NULL,   -- draft|running|stopping|stopped|failed
    target_id             TEXT REFERENCES target(id) ON DELETE SET NULL,
    scenario_json         TEXT NOT NULL DEFAULT '{}',  -- 场景参数快照（含 credential id，不含明文）
    target_concurrency    INTEGER NOT NULL DEFAULT 0,
    ramp_seconds          INTEGER NOT NULL DEFAULT 30,
    file_size             INTEGER NOT NULL DEFAULT 0,
    file_count            INTEGER NOT NULL DEFAULT 0,
    upload_percent        INTEGER NOT NULL DEFAULT 0,
    baseline_targets_json TEXT NOT NULL DEFAULT '[]',
    baseline_iterations   INTEGER NOT NULL DEFAULT 0,
    error                 TEXT NOT NULL DEFAULT '',
    created_at            TIMESTAMP NOT NULL,
    started_at            TIMESTAMP,
    ended_at              TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_task_created ON task(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_task_status  ON task(status);

CREATE TABLE IF NOT EXISTS task_slave (
    task_id     TEXT NOT NULL REFERENCES task(id) ON DELETE CASCADE,
    slave_id    TEXT NOT NULL,
    weight      INTEGER NOT NULL DEFAULT 1,
    quota       INTEGER NOT NULL DEFAULT 0,
    cmd_version INTEGER NOT NULL DEFAULT 0,
    cmd_ack     INTEGER NOT NULL DEFAULT 0,
    confirmed   INTEGER NOT NULL DEFAULT 0,   -- 1=已回 stop/ack
    PRIMARY KEY (task_id, slave_id)
);

-- ============ 任务汇总（永久保留）============
CREATE TABLE IF NOT EXISTS task_summary (
    task_id             TEXT PRIMARY KEY REFERENCES task(id) ON DELETE CASCADE,
    status              TEXT NOT NULL,
    started_at          TIMESTAMP,
    ended_at            TIMESTAMP,
    duration_sec        REAL    NOT NULL DEFAULT 0,
    target_concurrency  INTEGER NOT NULL DEFAULT 0,
    peak_concurrency    INTEGER NOT NULL DEFAULT 0,
    attempts_total      INTEGER NOT NULL DEFAULT 0,
    attempts_failed     INTEGER NOT NULL DEFAULT 0,
    completed_ok        INTEGER NOT NULL DEFAULT 0,
    completed_aborted   INTEGER NOT NULL DEFAULT 0,
    bytes_uploaded      INTEGER NOT NULL DEFAULT 0,
    bytes_downloaded    INTEGER NOT NULL DEFAULT 0,
    upload_bps          REAL    NOT NULL DEFAULT 0,
    download_bps        REAL    NOT NULL DEFAULT 0,
    total_bps           REAL    NOT NULL DEFAULT 0,
    p50_ms  REAL NOT NULL DEFAULT 0,
    p95_ms  REAL NOT NULL DEFAULT 0,
    p99_ms  REAL NOT NULL DEFAULT 0,
    p999_ms REAL NOT NULL DEFAULT 0,
    max_ms  REAL NOT NULL DEFAULT 0,
    redirect_json       TEXT    NOT NULL DEFAULT '{}',
    status_codes_json   TEXT NOT NULL DEFAULT '{}',
    slaves_confirmed    INTEGER NOT NULL DEFAULT 0,
    slaves_timed_out    INTEGER NOT NULL DEFAULT 0,
    created_at          TIMESTAMP NOT NULL
);

CREATE TABLE IF NOT EXISTS task_summary_slave (
    task_id             TEXT NOT NULL REFERENCES task(id) ON DELETE CASCADE,
    slave_id            TEXT NOT NULL,
    confirmed           INTEGER NOT NULL DEFAULT 0,
    attempts_total      INTEGER NOT NULL DEFAULT 0,
    attempts_failed     INTEGER NOT NULL DEFAULT 0,
    completed_ok        INTEGER NOT NULL DEFAULT 0,
    completed_aborted   INTEGER NOT NULL DEFAULT 0,
    bytes_uploaded      INTEGER NOT NULL DEFAULT 0,
    bytes_downloaded    INTEGER NOT NULL DEFAULT 0,
    p50_ms  REAL NOT NULL DEFAULT 0,
    p95_ms  REAL NOT NULL DEFAULT 0,
    p99_ms  REAL NOT NULL DEFAULT 0,
    status_codes_json   TEXT NOT NULL DEFAULT '{}',
    PRIMARY KEY (task_id, slave_id)
);

-- ============ 时序采样点（短期保留）============
CREATE TABLE IF NOT EXISTS sample (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id            TEXT NOT NULL,
    slave_id           TEXT NOT NULL,
    ts                 TIMESTAMP NOT NULL,
    target_concurrency INTEGER NOT NULL DEFAULT 0,
    actual_concurrency INTEGER NOT NULL DEFAULT 0,
    attempts_total     INTEGER NOT NULL DEFAULT 0,   -- 本拍增量
    attempts_failed    INTEGER NOT NULL DEFAULT 0,   -- 本拍增量
    completed_ok       INTEGER NOT NULL DEFAULT 0,   -- 本拍增量
    upload_bps         REAL    NOT NULL DEFAULT 0,   -- 上传速率（bit/s）
    download_bps       REAL    NOT NULL DEFAULT 0,   -- 下载速率（bit/s）
    cpu_percent        REAL    NOT NULL DEFAULT 0,
    mem_used_bytes     INTEGER NOT NULL DEFAULT 0,
    disk_read_bps      REAL    NOT NULL DEFAULT 0,
    disk_write_bps     REAL    NOT NULL DEFAULT 0,
    nic_rx_bps         REAL    NOT NULL DEFAULT 0,
    nic_tx_bps         REAL    NOT NULL DEFAULT 0,
    p50_ms             REAL    NOT NULL DEFAULT 0,   -- 截至该时刻的累计分位数（per-slave）
    p95_ms             REAL    NOT NULL DEFAULT 0,
    p99_ms             REAL    NOT NULL DEFAULT 0,
    global_p50_ms      REAL    NOT NULL DEFAULT 0,   -- 所有 worker 请求合并后的全局累计分位
    global_p95_ms      REAL    NOT NULL DEFAULT 0,
    global_p99_ms      REAL    NOT NULL DEFAULT 0,
    limit_reason       TEXT NOT NULL DEFAULT '',
    os_detail_json     TEXT NOT NULL DEFAULT '{}'   -- OS 指标细分（CPU/内存分项、磁盘IO、网卡流向）
);

CREATE TABLE IF NOT EXISTS maven_recording (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL DEFAULT '',
    domain        TEXT NOT NULL DEFAULT '',
    source        TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'recording',
    request_count INTEGER NOT NULL DEFAULT 0,
    error         TEXT NOT NULL DEFAULT '',
    file_path     TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMP NOT NULL,
    updated_at    TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_maven_recording_created ON maven_recording(created_at);

CREATE INDEX IF NOT EXISTS idx_sample_task_ts ON sample(task_id, ts);
CREATE INDEX IF NOT EXISTS idx_sample_ts       ON sample(ts);
-- 注：唯一索引 idx_sample_uniq（(task_id, slave_id, ts)）由 db.go 的迁移步骤创建——
-- 必须先清理老库的历史重复行再建索引，否则老库建索引会失败。

CREATE TABLE IF NOT EXISTS artifact_recording (
    id            TEXT PRIMARY KEY,
    tool          TEXT NOT NULL,
    name          TEXT NOT NULL DEFAULT '',
    domain        TEXT NOT NULL DEFAULT '',
    source        TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'recording',
    request_count INTEGER NOT NULL DEFAULT 0,
    error         TEXT NOT NULL DEFAULT '',
    file_path     TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMP NOT NULL,
    updated_at    TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifact_recording_tool_created ON artifact_recording(tool, created_at);
