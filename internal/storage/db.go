// Package storage 实现 master 的 SQLite 持久化。
//
// 使用 modernc.org/sqlite（纯 Go，无 cgo），可静态交叉编译。
package storage

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/PanC123/LEAP/internal/crypt"

	// modernc.org/sqlite 是纯 Go 的 SQLite 驱动（无 cgo，可静态交叉编译）。
	_ "modernc.org/sqlite"
)

// DBFileName 是数据库文件名。
const DBFileName = "bench.db"

// SchemaVersion 是当前表结构版本（每次列名/结构变更时递增）。
const SchemaVersion = "11"

// 错误哨兵。
var (
	// ErrNotFound 表示记录不存在。
	ErrNotFound = errors.New("记录不存在")
	// ErrAlreadyExists 表示记录已存在。
	ErrAlreadyExists = errors.New("记录已存在")
)

// schemaSQL 是内嵌的建表 DDL。
//
//go:embed schema.sql
var schemaSQL string

// sqlTx 是 sql.Tx 的别名，便于在事务辅助函数中复用。
type sqlTx = sql.Tx

// Store 是 SQLite 存储的入口。
type Store struct {
	db *sql.DB
}

// Open 打开（或创建）数据库，执行内嵌 DDL 完成迁移。
func Open(dataDir string) (*Store, error) {
	if dataDir == "" {
		return nil, errors.New("数据目录不能为空")
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	path := filepath.Join(dataDir, DBFileName)
	dsn := fmt.Sprintf(
		"file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_time_format=sqlite",
		path,
	)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	// SQLite 写并发有限，单连接可避免写锁争用（本项目写入量很小）。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接数据库失败: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// DB 暴露底层连接（仅用于测试与事务辅助）。
func (s *Store) DB() *sql.DB { return s.db }

// Close 关闭数据库。
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// migrate 执行内嵌 DDL 并做必要的列名迁移。
func (s *Store) migrate() error {
	if _, err := s.db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("执行建表语句失败: %w", err)
	}
	if err := s.migrateSampleColumns(); err != nil {
		return err
	}
	if err := s.migrateSummaryColumns(); err != nil {
		return err
	}
	if err := s.migrateSummaryRedirectColumn(); err != nil {
		return err
	}
	if err := s.migrateSampleDetailColumn(); err != nil {
		return err
	}
	if err := s.migrateSampleGlobalLatencyColumns(); err != nil {
		return err
	}
	if err := s.migrateSlaveNameColumn(); err != nil {
		return err
	}
	if err := s.migrateSampleUniqueIndex(); err != nil {
		return err
	}
	if err := s.migrateSampleBandwidthUnits(); err != nil {
		return err
	}
	// 请求明细已改为 master 数据目录下的 CSV 文件，旧库里的空表直接移除。
	if _, err := s.db.Exec(`DROP TABLE IF EXISTS request_log`); err != nil {
		return fmt.Errorf("移除旧 request_log 表失败: %w", err)
	}
	return s.recordSchemaVersion()
}

// migrateSampleColumns 迁移 sample 表的带宽列名：
//
//	旧列名 bytes_upload_bps / bytes_download_bps（字节/s）
//	新列名 upload_bps / download_bps（bit/s）
//
// 幂等：已是新列名则跳过；旧库升级后即可直接写入。
func (s *Store) migrateSampleColumns() error {
	cols, err := s.tableColumns("sample")
	if err != nil {
		return err
	}
	renames := []struct{ old, new string }{
		{"bytes_upload_bps", "upload_bps"},
		{"bytes_download_bps", "download_bps"},
	}
	for _, r := range renames {
		if !cols[r.old] || cols[r.new] {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE sample RENAME COLUMN %s TO %s", r.old, r.new)
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("迁移 sample 表列名 %s → %s 失败: %w", r.old, r.new, err)
		}
	}
	return nil
}

// migrateSampleBandwidthUnits 把旧采样点的带宽从 bytes/s 修正为 bit/s。
//
// 历史原因：master 聚合 slave 的累计字节差分时漏乘 8，导致 sample.upload_bps /
// download_bps 存的是 bytes/s，而实时图表来自 slave 的 rep.Bandwidth（bit/s）。
// 同一个任务在「实时」与「历史报告」里相差 8 倍。
//
// schema_version < 10 的库执行一次；新库没有历史采样点，直接跳过。
// 注意必须在 migrateSampleColumns 之后执行（旧列名 bytes_* 已被重命名）。
func (s *Store) migrateSampleBandwidthUnits() error {
	var version string
	err := s.db.QueryRow(`SELECT value FROM schema_meta WHERE key='schema_version'`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取 schema 版本失败: %w", err)
	}
	n, err := strconv.Atoi(version)
	if err != nil {
		return fmt.Errorf("解析 schema 版本 %q 失败: %w", version, err)
	}
	if n >= 10 {
		return nil
	}
	if _, err := s.db.Exec(`UPDATE sample
		SET upload_bps = upload_bps * 8,
		    download_bps = download_bps * 8`); err != nil {
		return fmt.Errorf("迁移采样点带宽单位失败: %w", err)
	}
	return nil
}

// migrateSummaryColumns 迁移 task_summary 表的带宽列名：
//
//	旧列名 upload_tps / download_tps / total_tps（数值实为 bit/s）
//	新列名 upload_bps / download_bps / total_bps（名实相符）
//
// 幂等：已是新列名则跳过；老库升级后即可直接读写。
func (s *Store) migrateSummaryColumns() error {
	cols, err := s.tableColumns("task_summary")
	if err != nil {
		return err
	}
	renames := []struct{ old, new string }{
		{"upload_tps", "upload_bps"},
		{"download_tps", "download_bps"},
		{"total_tps", "total_bps"},
	}
	for _, r := range renames {
		if !cols[r.old] || cols[r.new] {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE task_summary RENAME COLUMN %s TO %s", r.old, r.new)
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("迁移 task_summary 列名 %s → %s 失败: %w", r.old, r.new, err)
		}
	}
	return nil
}

// migrateSummaryRedirectColumn 为老库补 task_summary.redirect_json 列（幂等）。
//
// 新增：重定向跳的独立分位快照（JSON 序列化的 metrics.LatencySnapshot）。
func (s *Store) migrateSummaryRedirectColumn() error {
	cols, err := s.tableColumns("task_summary")
	if err != nil {
		return err
	}
	if cols["redirect_json"] {
		return nil
	}
	if _, err := s.db.Exec(`ALTER TABLE task_summary ADD COLUMN redirect_json TEXT NOT NULL DEFAULT '{}'`); err != nil {
		return fmt.Errorf("迁移 task_summary 增加 redirect_json 列失败: %w", err)
	}
	return nil
}

// migrateSampleDetailColumn 为老库补 sample.os_detail_json 列（幂等）。
//
// 该列存 OS 指标的细分部分（CPU 分项、内存分项、磁盘 IO 利用率、网卡按接口流向）。
func (s *Store) migrateSampleDetailColumn() error {
	cols, err := s.tableColumns("sample")
	if err != nil {
		return err
	}
	if cols["os_detail_json"] {
		return nil
	}
	if _, err := s.db.Exec(`ALTER TABLE sample ADD COLUMN os_detail_json TEXT NOT NULL DEFAULT '{}'`); err != nil {
		return fmt.Errorf("迁移 sample 增加 os_detail_json 列失败: %w", err)
	}
	return nil
}

// migrateSampleGlobalLatencyColumns 为老库补全局延迟分位列（幂等）。
//
// 旧采样点只有 per-slave 分位，历史回放只能取各 slave 最大值；
// 新采样点额外记录全局合并分位，回放才能与实时曲线同口径。老行默认 0，前端回落。
func (s *Store) migrateSampleGlobalLatencyColumns() error {
	cols, err := s.tableColumns("sample")
	if err != nil {
		return err
	}
	for _, name := range []string{"global_p50_ms", "global_p95_ms", "global_p99_ms"} {
		if cols[name] {
			continue
		}
		if _, err := s.db.Exec(fmt.Sprintf(
			"ALTER TABLE sample ADD COLUMN %s REAL NOT NULL DEFAULT 0", name)); err != nil {
			return fmt.Errorf("迁移 sample 增加 %s 列失败: %w", name, err)
		}
	}
	return nil
}

// migrateSlaveNameColumn 为老库补 slave.name 列（幂等）。
//
// 该列存用户自定义的节点名称（图表图例显示用）。
func (s *Store) migrateSlaveNameColumn() error {
	cols, err := s.tableColumns("slave")
	if err != nil {
		return err
	}
	if cols["name"] {
		return nil
	}
	if _, err := s.db.Exec(`ALTER TABLE slave ADD COLUMN name TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("迁移 slave 增加 name 列失败: %w", err)
	}
	return nil
}

// migrateSampleUniqueIndex 清理历史重复行并建立唯一索引。
//
// 老版本的 flusher 每 10 秒会把同一批点重复写一遍，导致 (task_id, slave_id, ts)
// 出现重复行；先按「保留最小 id」去重，再建唯一索引兜底。
// 两者都是幂等的，新库与老库都能安全执行。
func (s *Store) migrateSampleUniqueIndex() error {
	if _, err := s.db.Exec(`
		DELETE FROM sample WHERE id NOT IN (
			SELECT MIN(id) FROM sample GROUP BY task_id, slave_id, ts
		)`); err != nil {
		return fmt.Errorf("清理重复采样点失败: %w", err)
	}
	if _, err := s.db.Exec(
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_sample_uniq ON sample(task_id, slave_id, ts)`,
	); err != nil {
		return fmt.Errorf("建立采样点唯一索引失败: %w", err)
	}
	return nil
}

// tableColumns 返回表的列名集合。
func (s *Store) tableColumns(table string) (map[string]bool, error) {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, fmt.Errorf("读取表 %s 结构失败: %w", table, err)
	}
	defer rows.Close()

	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt any
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return nil, fmt.Errorf("扫描表 %s 结构失败: %w", table, err)
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// recordSchemaVersion 记录表结构版本，便于排查。
func (s *Store) recordSchemaVersion() error {
	_, err := s.db.Exec(`
		INSERT INTO schema_meta (key, value) VALUES ('schema_version', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, SchemaVersion)
	if err != nil {
		return fmt.Errorf("记录 schema 版本失败: %w", err)
	}
	return nil
}

// Tx 在事务中执行 fn，出错自动回滚。
func (s *Store) Tx(fn func(tx *sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开启事务失败: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

// utc 把时间规整为 UTC（SQLite 中的时间统一口径）。
func utc(t time.Time) time.Time {
	if t.IsZero() {
		return time.Unix(0, 0).UTC()
	}
	return t.UTC()
}

// nullIfEmpty 把空字符串转成 NULL（外键列必须用 NULL 表示「无关联」）。
func nullIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// nullTime 把可空时间转成可空参数。
func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return utc(*t)
}

// normTimePtr 把可空时间列规整为 UTC。
func normTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.UTC()
	return &v
}

// newID 生成带前缀的业务 ID。
func newID(prefix string) (string, error) {
	id, err := crypt.NewID(prefix)
	if err != nil {
		return "", err
	}
	return id, nil
}
