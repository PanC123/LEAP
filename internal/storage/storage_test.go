package storage

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/crypt"
)

// newTestStore 在临时目录上创建真实 SQLite 数据库。
func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestCoreTablesAreUsable 验证核心表可建可写可读。
func TestCoreTablesAreUsable(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()

	// slave
	slave := SlaveRow{
		ID: "slv_1", Label: "节点 1", Hostname: "host1", OS: "linux", Arch: "amd64",
		Role: "worker", State: "pending", TokenHash: crypt.HashToken("tok"),
		Weight: 1, DiskWatermark: 0.9, FirstSeenAt: now, LastSeenAt: now,
	}
	if err := s.UpsertSlave(slave); err != nil {
		t.Fatalf("写入 slave 失败: %v", err)
	}
	got, err := s.GetSlave("slv_1")
	if err != nil {
		t.Fatalf("读取 slave 失败: %v", err)
	}
	if got.Hostname != "host1" || got.State != "pending" {
		t.Errorf("读回 slave = %+v", got)
	}

	// credential
	keyring, err := NewKeyring(s)
	if err != nil {
		t.Fatalf("初始化 keyring 失败: %v", err)
	}
	ct, nonce, err := keyring.Encrypt([]byte("admin:test-secret"))
	if err != nil {
		t.Fatalf("加密凭据失败: %v", err)
	}
	cred := CredentialRow{
		ID: "cred_1", Name: "bench", Kind: "basic", Username: "admin",
		SecretCT: ct, SecretNonce: nonce, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertCredential(cred); err != nil {
		t.Fatalf("写入凭据失败: %v", err)
	}

	// target
	target := TargetRow{
		ID: "tgt_1", Name: "local", BaseURL: "http://artifactory.example.com:8082",
		RepoPath: "bench-local", CredentialID: "cred_1", CreatedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertTarget(target); err != nil {
		t.Fatalf("写入目标失败: %v", err)
	}

	// task + task_slave
	task := TaskRow{
		ID: "tsk_1", Name: "并发测试", Kind: "generic_upload", Status: "draft",
		ScenarioJSON: "{}", TargetConcurrency: 100, RampSeconds: 30, CreatedAt: now,
	}
	if err := s.UpsertTask(task); err != nil {
		t.Fatalf("写入任务失败: %v", err)
	}
	if err := s.UpsertTaskSlave(TaskSlaveRow{
		TaskID: "tsk_1", SlaveID: "slv_1", Weight: 1, Quota: 100, CmdVersion: 1,
	}); err != nil {
		t.Fatalf("写入任务从属记录失败: %v", err)
	}

	// task_summary + task_summary_slave
	sum := TaskSummary{
		TaskID: "tsk_1", Status: "stopped", StartedAt: &now, EndedAt: &now,
		DurationSec: 12.5, TargetConcurrency: 100, PeakConcurrency: 98,
		AttemptsTotal: 1000, AttemptsFailed: 5, CompletedOK: 995,
		BytesUploaded: 1024, BytesDownloaded: 2048,
		P50Ms: 1.5, P95Ms: 3.5, P99Ms: 5.5, P999Ms: 9.5, MaxMs: 12,
		StatusCodes:     map[string]uint64{"200": 995, "500": 5},
		SlavesConfirmed: 1, CreatedAt: now,
	}
	if err := s.UpsertTaskSummary(sum); err != nil {
		t.Fatalf("写入任务汇总失败: %v", err)
	}
	if err := s.UpsertTaskSummarySlave(TaskSummarySlave{
		TaskID: "tsk_1", SlaveID: "slv_1", Confirmed: true, AttemptsTotal: 1000,
		CompletedOK: 995, BytesUploaded: 1024, StatusCodes: map[string]uint64{"200": 995},
	}); err != nil {
		t.Fatalf("写入单 slave 汇总失败: %v", err)
	}

	// sample
	if err := s.UpsertSample([]SampleRow{{
		TaskID: "tsk_1", SlaveID: "slv_1", TS: now, ActualConcurrency: 50,
		UploadBps: 1024, CPUPercent: 12.5, LimitReason: "none",
		P95Ms: 12.3, GlobalP95Ms: 11.7,
	}}); err != nil {
		t.Fatalf("写入采样点失败: %v", err)
	}

	// 回读校验
	if got, err := s.GetTask("tsk_1"); err != nil || got.TargetConcurrency != 100 {
		t.Errorf("读取任务失败: %+v, %v", got, err)
	}
	if got, err := s.GetTaskSummary("tsk_1"); err != nil || got.AttemptsTotal != 1000 {
		t.Errorf("读取任务汇总失败: %+v, %v", got, err)
	}
	if got, err := s.ListTaskSlaves("tsk_1"); err != nil || len(got) != 1 {
		t.Errorf("读取任务从属记录失败: %+v, %v", got, err)
	}
	if got, err := s.ListTaskSummarySlaves("tsk_1"); err != nil || len(got) != 1 {
		t.Errorf("读取单 slave 汇总失败: %+v, %v", got, err)
	}
	if got, err := s.ListSamples("tsk_1", "", time.Time{}, 0); err != nil || len(got) != 1 {
		t.Errorf("读取采样点失败: %+v, %v", got, err)
	} else if got[0].GlobalP95Ms != 11.7 {
		t.Errorf("全局 p95 读回 = %v, 期望 11.7", got[0].GlobalP95Ms)
	}
	if got, err := s.ListSlaves(); err != nil || len(got) != 1 {
		t.Errorf("读取 slave 列表失败: %+v, %v", got, err)
	}
	if got, err := s.ListTargets(); err != nil || len(got) != 1 {
		t.Errorf("读取目标列表失败: %+v, %v", got, err)
	}
	if got, err := s.ListCredentials(); err != nil || len(got) != 1 {
		t.Errorf("读取凭据列表失败: %+v, %v", got, err)
	}
}

// TestCredentialSecretIsEncrypted 验证：DB 中的 secret_ct 与明文不相等，且可正确解密。
func TestCredentialSecretIsEncrypted(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()

	keyring, err := NewKeyring(s)
	if err != nil {
		t.Fatalf("初始化 keyring 失败: %v", err)
	}
	plain := []byte("test-secret")
	ct, nonce, err := keyring.Encrypt(plain)
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	if bytes.Equal(ct, plain) {
		t.Fatal("密文不应与明文相同")
	}
	if err := s.UpsertCredential(CredentialRow{
		ID: "cred_1", Name: "bench", Kind: "basic", Username: "admin",
		SecretCT: ct, SecretNonce: nonce, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("写入凭据失败: %v", err)
	}

	row, err := s.GetCredential("cred_1")
	if err != nil {
		t.Fatalf("读取凭据失败: %v", err)
	}
	if bytes.Equal(row.SecretCT, plain) {
		t.Fatal("DB 中的 secret_ct 不应等于明文")
	}
	got, err := keyring.Decrypt(row.SecretCT, row.SecretNonce)
	if err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Errorf("解密结果 = %q, 期望 %q", got, plain)
	}

	// 掩码展示不包含明文。
	view := row.View(string(plain))
	if bytes.Contains([]byte(view.Masked), plain) {
		t.Errorf("掩码不应包含明文: %q", view.Masked)
	}
}

// TestUpsertSampleSplitsBatches 验证：写入 2500 行自动分 3 批，行数正确。
func TestUpsertSampleSplitsBatches(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()

	rows := make([]SampleRow, 0, 2500)
	for i := 0; i < 2500; i++ {
		rows = append(rows, SampleRow{
			TaskID: "tsk_1", SlaveID: "slv_1", TS: now.Add(time.Duration(i) * time.Second),
			ActualConcurrency: i % 100, AttemptsTotal: uint64(i),
		})
	}
	if err := s.UpsertSample(rows); err != nil {
		t.Fatalf("批量写入失败: %v", err)
	}
	n, err := s.CountSamples("tsk_1")
	if err != nil {
		t.Fatalf("统计采样点失败: %v", err)
	}
	if n != 2500 {
		t.Errorf("采样点数 = %d, 期望 2500", n)
	}
}

// TestDeleteExpiredSamples 验证：清理删除过期行且保留未过期行。
func TestDeleteExpiredSamples(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()

	rows := []SampleRow{
		{TaskID: "tsk_1", SlaveID: "slv_1", TS: now.Add(-72 * time.Hour)},
		{TaskID: "tsk_1", SlaveID: "slv_1", TS: now.Add(-48 * time.Hour)},
		{TaskID: "tsk_1", SlaveID: "slv_1", TS: now.Add(-1 * time.Hour)},
	}
	if err := s.UpsertSample(rows); err != nil {
		t.Fatalf("写入采样点失败: %v", err)
	}
	deleted, err := s.DeleteExpiredSamples(now.Add(-24 * time.Hour))
	if err != nil {
		t.Fatalf("清理过期采样点失败: %v", err)
	}
	if deleted != 2 {
		t.Errorf("删除行数 = %d, 期望 2", deleted)
	}
	n, err := s.CountSamples("tsk_1")
	if err != nil {
		t.Fatalf("统计采样点失败: %v", err)
	}
	if n != 1 {
		t.Errorf("剩余采样点数 = %d, 期望 1", n)
	}
}

// TestTaskSummaryCascadeDelete 验证：task 被删除后汇总级联清理。
func TestTaskSummaryCascadeDelete(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()

	if err := s.UpsertTask(TaskRow{ID: "tsk_1", Name: "t", Kind: "generic_upload", Status: "running", CreatedAt: now}); err != nil {
		t.Fatalf("写入任务失败: %v", err)
	}
	if err := s.UpsertTaskSummary(TaskSummary{TaskID: "tsk_1", Status: "stopped", CreatedAt: now}); err != nil {
		t.Fatalf("写入汇总失败: %v", err)
	}
	if err := s.UpsertTaskSummarySlave(TaskSummarySlave{TaskID: "tsk_1", SlaveID: "slv_1"}); err != nil {
		t.Fatalf("写入单 slave 汇总失败: %v", err)
	}
	if err := s.DeleteTask("tsk_1"); err != nil {
		t.Fatalf("删除任务失败: %v", err)
	}
	if _, err := s.GetTaskSummary("tsk_1"); err == nil {
		t.Error("任务删除后汇总应被级联清理")
	}
	slaves, err := s.ListTaskSummarySlaves("tsk_1")
	if err != nil {
		t.Fatalf("查询单 slave 汇总失败: %v", err)
	}
	if len(slaves) != 0 {
		t.Errorf("任务删除后单 slave 汇总应被级联清理，实际 %d 条", len(slaves))
	}
}

// TestBootstrapTokenLifecycle 验证：引导码生成、轮换、吊销。
func TestBootstrapTokenLifecycle(t *testing.T) {
	s := newTestStore(t)

	token, err := s.EnsureBootstrapToken()
	if err != nil {
		t.Fatalf("生成引导码失败: %v", err)
	}
	if len(token) != 64 {
		t.Errorf("引导码长度 = %d, 期望 64", len(token))
	}
	again, err := s.EnsureBootstrapToken()
	if err != nil {
		t.Fatalf("读取引导码失败: %v", err)
	}
	if again != token {
		t.Error("已存在引导码时应保持不变")
	}

	rotated, err := s.RotateBootstrapToken()
	if err != nil {
		t.Fatalf("轮换引导码失败: %v", err)
	}
	if rotated == token {
		t.Error("轮换后引导码应变化")
	}
	hash, err := s.BootstrapTokenHash()
	if err != nil {
		t.Fatalf("读取引导码哈希失败: %v", err)
	}
	if hash != crypt.HashToken(rotated) {
		t.Error("引导码哈希不匹配")
	}

	if err := s.RevokeBootstrapToken(); err != nil {
		t.Fatalf("吊销引导码失败: %v", err)
	}
	if !s.IsBootstrapRevoked() {
		t.Error("引导码应处于吊销状态")
	}
}

// TestSettingsCRUD 验证：设置项可写可读。
func TestSettingsCRUD(t *testing.T) {
	s := newTestStore(t)
	if err := s.SetSetting("ramp_seconds", "30"); err != nil {
		t.Fatalf("写设置失败: %v", err)
	}
	got, err := s.GetSetting("ramp_seconds")
	if err != nil {
		t.Fatalf("读设置失败: %v", err)
	}
	if got != "30" {
		t.Errorf("设置值 = %q, 期望 30", got)
	}
	if err := s.SetSetting("ramp_seconds", "60"); err != nil {
		t.Fatalf("覆盖设置失败: %v", err)
	}
	got, _ = s.GetSetting("ramp_seconds")
	if got != "60" {
		t.Errorf("设置值 = %q, 期望 60", got)
	}
	all, err := s.AllSettings()
	if err != nil {
		t.Fatalf("读全部设置失败: %v", err)
	}
	if all["ramp_seconds"] != "60" {
		t.Errorf("全部设置 = %v", all)
	}
	if _, err := s.GetSetting("missing"); err == nil {
		t.Error("不存在的设置应返回错误")
	}
}

// TestKeyringSurvivesRestart 验证：重启后（重新加载）凭据仍可解密。
func TestKeyringSurvivesRestart(t *testing.T) {
	s := newTestStore(t)

	keyring, err := NewKeyring(s)
	if err != nil {
		t.Fatalf("初始化 keyring 失败: %v", err)
	}
	ct, nonce, err := keyring.Encrypt([]byte("secret"))
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	keyring2, err := NewKeyring(s)
	if err != nil {
		t.Fatalf("重新加载 keyring 失败: %v", err)
	}
	got, err := keyring2.Decrypt(ct, nonce)
	if err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	if string(got) != "secret" {
		t.Errorf("解密结果 = %q, 期望 secret", got)
	}
}

// TestSampleColumnMigration 验证：旧库（sample 表用旧的 bytes_*_bps 列名、字节/s）
// 升级后列名被迁移为 upload_bps / download_bps（bit/s），且可正常写入。
func TestSampleColumnMigration(t *testing.T) {
	dir := t.TempDir()

	// 先用旧结构建库（模拟历史版本）。
	legacy, err := sql.Open("sqlite", "file:"+filepath.Join(dir, DBFileName))
	if err != nil {
		t.Fatalf("打开旧库失败: %v", err)
	}
	_, err = legacy.Exec(`
		CREATE TABLE sample (
			id                 INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id            TEXT NOT NULL,
			slave_id           TEXT NOT NULL,
			ts                 TIMESTAMP NOT NULL,
			target_concurrency INTEGER NOT NULL DEFAULT 0,
			actual_concurrency INTEGER NOT NULL DEFAULT 0,
			attempts_total     INTEGER NOT NULL DEFAULT 0,
			attempts_failed    INTEGER NOT NULL DEFAULT 0,
			completed_ok       INTEGER NOT NULL DEFAULT 0,
			bytes_upload_bps   REAL    NOT NULL DEFAULT 0,
			bytes_download_bps REAL    NOT NULL DEFAULT 0,
			cpu_percent        REAL    NOT NULL DEFAULT 0,
			mem_used_bytes     INTEGER NOT NULL DEFAULT 0,
			disk_read_bps      REAL    NOT NULL DEFAULT 0,
			disk_write_bps     REAL    NOT NULL DEFAULT 0,
			nic_rx_bps         REAL    NOT NULL DEFAULT 0,
			nic_tx_bps         REAL    NOT NULL DEFAULT 0,
			p50_ms             REAL    NOT NULL DEFAULT 0,
			p95_ms             REAL    NOT NULL DEFAULT 0,
			p99_ms             REAL    NOT NULL DEFAULT 0,
			limit_reason       TEXT NOT NULL DEFAULT ''
		)`)
	if err != nil {
		t.Fatalf("建旧表失败: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("关闭旧库失败: %v", err)
	}

	// 打开 store → 触发迁移。
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("打开 store 失败: %v", err)
	}
	defer s.Close()

	cols, err := s.tableColumns("sample")
	if err != nil {
		t.Fatalf("读取表结构失败: %v", err)
	}
	if !cols["upload_bps"] || !cols["download_bps"] {
		t.Errorf("迁移后应存在 upload_bps/download_bps 列，实际列：%v", cols)
	}
	if cols["bytes_upload_bps"] || cols["bytes_download_bps"] {
		t.Errorf("迁移后不应残留旧列名，实际列：%v", cols)
	}

	// 迁移后写入正常。
	now := time.Now().UTC()
	if err := s.UpsertSample([]SampleRow{{
		TaskID: "tsk_1", SlaveID: "slv_1", TS: now, UploadBps: 8000, DownloadBps: 4000,
	}}); err != nil {
		t.Fatalf("迁移后写入失败: %v", err)
	}
	rows, err := s.ListSamples("tsk_1", "", time.Time{}, 0)
	if err != nil {
		t.Fatalf("读取采样点失败: %v", err)
	}
	if len(rows) != 1 || rows[0].UploadBps != 8000 {
		t.Errorf("迁移后读写不一致: %+v", rows)
	}

	// 二次打开不应报错（迁移幂等）。
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer s2.Close()
}

// TestSampleDedupeMigrationAndUniqueIndex 验证：
// ① 老库里的重复行被迁移清理（每个 (task_id, slave_id, ts) 只留一行）；
// ② 唯一索引建好后，重复写同一时间戳不会新增行、也不会报错。
func TestSampleDedupeMigrationAndUniqueIndex(t *testing.T) {
	dir := t.TempDir()

	// 造一个含重复行的老库。
	legacy, err := sql.Open("sqlite", "file:"+filepath.Join(dir, DBFileName))
	if err != nil {
		t.Fatalf("打开旧库失败: %v", err)
	}
	if _, err := legacy.Exec(`
		CREATE TABLE sample (
			id                 INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id            TEXT NOT NULL,
			slave_id           TEXT NOT NULL,
			ts                 TIMESTAMP NOT NULL,
			target_concurrency INTEGER NOT NULL DEFAULT 0,
			actual_concurrency INTEGER NOT NULL DEFAULT 0,
			attempts_total     INTEGER NOT NULL DEFAULT 0,
			attempts_failed    INTEGER NOT NULL DEFAULT 0,
			completed_ok       INTEGER NOT NULL DEFAULT 0,
			bytes_upload_bps   REAL    NOT NULL DEFAULT 0,
			bytes_download_bps REAL    NOT NULL DEFAULT 0,
			cpu_percent        REAL    NOT NULL DEFAULT 0,
			mem_used_bytes     INTEGER NOT NULL DEFAULT 0,
			disk_read_bps      REAL    NOT NULL DEFAULT 0,
			disk_write_bps     REAL    NOT NULL DEFAULT 0,
			nic_rx_bps         REAL    NOT NULL DEFAULT 0,
			nic_tx_bps         REAL    NOT NULL DEFAULT 0,
			p50_ms             REAL    NOT NULL DEFAULT 0,
			p95_ms             REAL    NOT NULL DEFAULT 0,
			p99_ms             REAL    NOT NULL DEFAULT 0,
			limit_reason       TEXT NOT NULL DEFAULT ''
		)`); err != nil {
		t.Fatalf("建旧表失败: %v", err)
	}
	// 同一个时间戳写 8 次（模拟修复前的重复写）。
	for i := 0; i < 8; i++ {
		if _, err := legacy.Exec(`
			INSERT INTO sample (task_id, slave_id, ts, attempts_total)
			VALUES ('tsk_x', '', '2026-01-01T00:00:00Z', ?)`, i); err != nil {
			t.Fatalf("插入重复行失败: %v", err)
		}
	}
	if _, err := legacy.Exec(`CREATE INDEX idx_sample_task_ts ON sample(task_id, ts)`); err != nil {
		t.Fatalf("建旧索引失败: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("关闭旧库失败: %v", err)
	}

	// 打开 store → 触发去重 + 唯一索引迁移。
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("打开 store 失败: %v", err)
	}
	defer s.Close()

	n, err := s.CountSamples("tsk_x")
	if err != nil {
		t.Fatalf("统计采样点失败: %v", err)
	}
	if n != 1 {
		t.Errorf("迁移后采样点数 = %d, 期望 1（重复行应被清理）", n)
	}

	// 唯一索引建好后，重复写同一时间戳不新增行也不报错。
	row := SampleRow{TaskID: "tsk_x", SlaveID: "", TS: time.Now().UTC(), AttemptsTotal: 1}
	for i := 0; i < 3; i++ {
		if err := s.UpsertSample([]SampleRow{row}); err != nil {
			t.Fatalf("重复写入失败: %v", err)
		}
	}
	n2, err := s.CountSamples("tsk_x")
	if err != nil {
		t.Fatalf("统计采样点失败: %v", err)
	}
	if n2 != 2 {
		t.Errorf("重复写同一时间戳后行数 = %d, 期望 2（原 1 行 + 新时间戳 1 行）", n2)
	}
}

// TestMigrateAddsMissingColumns 验证：老库（缺新列）被打开时自动补齐列。
//
// 背景：加列时只改 schema.sql 而漏写迁移函数，会让**所有存量部署启动即失败**
// （SQL: no such column）。这个测试模拟老库结构，确保迁移真的补上了列。
func TestMigrateAddsMissingColumns(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DBFileName)

	// 1. 先用当前代码建库（拿到完整结构）。
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("建库失败: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	// 2. 手工删掉新加的列，模拟老库。
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("打开老库失败: %v", err)
	}
	for _, stmt := range []string{
		`ALTER TABLE slave DROP COLUMN name`,
		`ALTER TABLE sample DROP COLUMN os_detail_json`,
		`ALTER TABLE sample DROP COLUMN global_p50_ms`,
		`ALTER TABLE sample DROP COLUMN global_p95_ms`,
		`ALTER TABLE sample DROP COLUMN global_p99_ms`,
		`ALTER TABLE task_summary DROP COLUMN redirect_json`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("构造老库失败（%s）: %v", stmt, err)
		}
	}
	db.Close()

	// 3. 重新打开：迁移应自动补回这些列。
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("老库迁移后打开失败: %v", err)
	}
	defer s2.Close()

	for table, col := range map[string]string{
		"slave":        "name",
		"sample":       "os_detail_json",
		"task_summary": "redirect_json",
	} {
		cols, err := s2.tableColumns(table)
		if err != nil {
			t.Fatalf("读取 %s 结构失败: %v", table, err)
		}
		if !cols[col] {
			t.Errorf("迁移后 %s 表仍缺列 %s", table, col)
		}
	}
	sampleCols, err := s2.tableColumns("sample")
	if err != nil {
		t.Fatalf("读取 sample 结构失败: %v", err)
	}
	for _, col := range []string{"global_p50_ms", "global_p95_ms", "global_p99_ms"} {
		if !sampleCols[col] {
			t.Errorf("迁移后 sample 表仍缺列 %s", col)
		}
	}

	// 4. 补列后读写必须正常（这是老库启动失败的真实表现）。
	now := time.Now().UTC()
	slave := SlaveRow{
		ID: "slv_m", Label: "n", Hostname: "h", Name: "自定义名",
		OS: "linux", Arch: "amd64", Role: "worker", State: "pending",
		TokenHash: crypt.HashToken("tok2"), Weight: 1, DiskWatermark: 0.9,
		FirstSeenAt: now, LastSeenAt: now,
	}
	if err := s2.UpsertSlave(slave); err != nil {
		t.Fatalf("迁移后写入 slave 失败: %v", err)
	}
	got, err := s2.GetSlave("slv_m")
	if err != nil {
		t.Fatalf("迁移后读取 slave 失败: %v", err)
	}
	if got.Name != "自定义名" {
		t.Errorf("读回 name = %q, 期望 %q", got.Name, "自定义名")
	}
}

// TestDeleteTaskCascades 验证：删除任务时，关联的采样点与汇单一并删除。
//
// 背景：只删 task 行会留下孤儿数据（采样点持续占空间、清理统计失真）。
func TestDeleteTaskCascades(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()

	// 建任务。
	if err := s.UpsertTask(TaskRow{
		ID: "tsk_del", Name: "待删除", Kind: "generic_upload", Status: "stopped",
		TargetConcurrency: 1, RampSeconds: 0, FileSize: 1024, FileCount: 1,
		CreatedAt: now, StartedAt: &now, EndedAt: &now,
	}); err != nil {
		t.Fatalf("写入任务失败: %v", err)
	}

	// 造关联数据：采样点 + 汇总。
	if err := s.UpsertSample([]SampleRow{{
		TaskID: "tsk_del", SlaveID: "slv_1", TS: now, ActualConcurrency: 1,
	}}); err != nil {
		t.Fatalf("写入采样点失败: %v", err)
	}
	if err := s.UpsertTaskSummary(TaskSummary{
		TaskID: "tsk_del", Status: "stopped", CreatedAt: now,
		StartedAt: &now, EndedAt: &now,
	}); err != nil {
		t.Fatalf("写入汇总失败: %v", err)
	}

	// 删除任务。
	if err := s.DeleteTask("tsk_del"); err != nil {
		t.Fatalf("删除任务失败: %v", err)
	}

	// 校验：关联数据都没了。
	if n, err := s.CountSamples("tsk_del"); err != nil {
		t.Fatalf("统计采样点失败: %v", err)
	} else if n != 0 {
		t.Errorf("残留采样点 %d 条，期望 0", n)
	}
	if _, err := s.GetTaskSummary("tsk_del"); err == nil {
		t.Errorf("汇总仍存在，期望已被级联删除")
	}
	if _, err := s.GetTask("tsk_del"); err == nil {
		t.Errorf("任务仍存在，期望已被删除")
	}
}

// TestCleanupTasksBefore 验证：按时间清理任务，保留期内的任务不受影响。
func TestCleanupTasksBefore(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -30)

	for _, row := range []TaskRow{
		{ID: "tsk_old", Name: "旧", Kind: "generic_upload", Status: "stopped", CreatedAt: old},
		{ID: "tsk_new", Name: "新", Kind: "generic_upload", Status: "stopped", CreatedAt: now},
	} {
		if err := s.UpsertTask(row); err != nil {
			t.Fatalf("写入任务失败: %v", err)
		}
	}

	n, err := s.CleanupTasksBefore(now.AddDate(0, 0, -7))
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if n != 1 {
		t.Errorf("清理任务数 = %d, 期望 1", n)
	}
	if _, err := s.GetTask("tsk_old"); err == nil {
		t.Errorf("旧任务仍存在，期望已删除")
	}
	if _, err := s.GetTask("tsk_new"); err != nil {
		t.Errorf("新任务被误删: %v", err)
	}
}

// TestSampleBandwidthUnitMigration 验证 schema_version<10 的旧库会把采样点带宽
// 从 bytes/s 修正为 bit/s，且迁移只执行一次。
func TestSampleBandwidthUnitMigration(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("打开 store 失败: %v", err)
	}
	now := time.Now().UTC()
	if err := s.UpsertSample([]SampleRow{{
		TaskID: "tsk_bw", SlaveID: "slv_a", TS: now, UploadBps: 1000, DownloadBps: 500,
	}}); err != nil {
		t.Fatalf("写入采样点失败: %v", err)
	}
	// 模拟旧版本库：当前 Open 已写入 10，改回 9 后重开触发迁移。
	if _, err := s.DB().Exec(`UPDATE schema_meta SET value='9' WHERE key='schema_version'`); err != nil {
		t.Fatalf("设置旧版本失败: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关闭 store 失败: %v", err)
	}

	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("重新打开 store 失败: %v", err)
	}
	defer s2.Close()
	rows, err := s2.ListSamples("tsk_bw", "slv_a", time.Time{}, 0)
	if err != nil {
		t.Fatalf("读取采样点失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("采样点数 = %d, 期望 1", len(rows))
	}
	if rows[0].UploadBps != 8000 || rows[0].DownloadBps != 4000 {
		t.Errorf("迁移后带宽 = (%v, %v), 期望 (8000, 4000)", rows[0].UploadBps, rows[0].DownloadBps)
	}

	// 再开一次不应再次放大（幂等）。
	if err := s2.Close(); err != nil {
		t.Fatalf("关闭 store 失败: %v", err)
	}
	s3, err := Open(dir)
	if err != nil {
		t.Fatalf("第三次打开 store 失败: %v", err)
	}
	defer s3.Close()
	rows, err = s3.ListSamples("tsk_bw", "slv_a", time.Time{}, 0)
	if err != nil {
		t.Fatalf("读取采样点失败: %v", err)
	}
	if len(rows) != 1 || rows[0].UploadBps != 8000 {
		t.Errorf("二次迁移后带宽 = %+v, 期望仍为 8000", rows)
	}
}
