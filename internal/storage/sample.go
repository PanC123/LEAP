package storage

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// sampleBatchSize 是单批写入的最大行数。
//
// SQLite 的变量上限约 32766，sample 表 24 列 → 单批最多约 1365 行；
// 这里保守取 1000 行/批（架构文档 §7.1 规则 4）。
const sampleBatchSize = 1000

// SampleRow 是一条时序采样点。
type SampleRow struct {
	TaskID            string    `json:"task_id"`
	SlaveID           string    `json:"slave_id"`
	TS                time.Time `json:"ts"`
	TargetConcurrency int       `json:"target_concurrency"`
	ActualConcurrency int       `json:"actual_concurrency"`
	AttemptsTotal     uint64    `json:"attempts_total"`
	AttemptsFailed    uint64    `json:"attempts_failed"`
	CompletedOK       uint64    `json:"completed_ok"`
	UploadBps         float64   `json:"upload_bps"`   // bit/s
	DownloadBps       float64   `json:"download_bps"` // bit/s
	CPUPercent        float64   `json:"cpu_percent"`
	MemUsedBytes      uint64    `json:"mem_used_bytes"`
	DiskReadBps       float64   `json:"disk_read_bps"`
	DiskWriteBps      float64   `json:"disk_write_bps"`
	NICRxBps          float64   `json:"nic_rx_bps"`
	NICTxBps          float64   `json:"nic_tx_bps"`
	P50Ms             float64   `json:"p50_ms"`
	P95Ms             float64   `json:"p95_ms"`
	P99Ms             float64   `json:"p99_ms"`
	// 全局分位（所有 worker 的请求合并后计算）；历史报告回放用它匹配实时口径。
	// 老数据没有这三列时为 0，前端回落到 per-slave 最大值。
	GlobalP50Ms float64 `json:"global_p50_ms,omitempty"`
	GlobalP95Ms float64 `json:"global_p95_ms,omitempty"`
	GlobalP99Ms float64 `json:"global_p99_ms,omitempty"`
	LimitReason string  `json:"limit_reason"`

	// OSDetail 是 OS 指标的细分部分（CPU 分项、内存分项、磁盘 IO 利用率、网卡按接口流向）。
	//
	// 用单列 JSON 存储而非几十个独立列：字段会持续演进
	// （加一列就要改 schema + 迁移 + 前后端）。monitor 与 worker 都会写。
	OSDetail map[string]any `json:"os_detail,omitempty"`
}

// sampleColumns 是 sample 表的列顺序（与 schema.sql 保持一致）。
const sampleColumns = `task_id, slave_id, ts, target_concurrency, actual_concurrency,
	attempts_total, attempts_failed, completed_ok, upload_bps, download_bps,
	cpu_percent, mem_used_bytes, disk_read_bps, disk_write_bps, nic_rx_bps, nic_tx_bps,
	p50_ms, p95_ms, p99_ms, global_p50_ms, global_p95_ms, global_p99_ms,
	limit_reason, os_detail_json`

// UpsertSample 批量写入采样点（按 1000 行/批分片，单事务提交）。
func (s *Store) UpsertSample(rows []SampleRow) error {
	if len(rows) == 0 {
		return nil
	}
	return s.Tx(func(tx *sqlTx) error {
		for start := 0; start < len(rows); start += sampleBatchSize {
			end := start + sampleBatchSize
			if end > len(rows) {
				end = len(rows)
			}
			if err := insertSampleBatch(tx, rows[start:end]); err != nil {
				return err
			}
		}
		return nil
	})
}

// insertSampleBatch 用多值 INSERT 写入一批采样点。
func insertSampleBatch(tx *sqlTx, rows []SampleRow) error {
	if len(rows) == 0 {
		return nil
	}
	var sb strings.Builder
	sb.WriteString("INSERT INTO sample (")
	sb.WriteString(sampleColumns)
	sb.WriteString(") VALUES ")
	args := make([]any, 0, len(rows)*24)
	for i, row := range rows {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString("(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
		args = append(args,
			row.TaskID, row.SlaveID, utc(row.TS), row.TargetConcurrency, row.ActualConcurrency,
			row.AttemptsTotal, row.AttemptsFailed, row.CompletedOK, row.UploadBps,
			row.DownloadBps, row.CPUPercent, row.MemUsedBytes, row.DiskReadBps,
			row.DiskWriteBps, row.NICRxBps, row.NICTxBps, row.P50Ms, row.P95Ms, row.P99Ms,
			row.GlobalP50Ms, row.GlobalP95Ms, row.GlobalP99Ms,
			row.LimitReason, marshalJSON(row.OSDetail))
	}
	// ON CONFLICT DO NOTHING：唯一索引 (task_id, slave_id, ts) 兜底，重复写不报错也不重复入库。
	sb.WriteString(" ON CONFLICT(task_id, slave_id, ts) DO NOTHING")
	if _, err := tx.Exec(sb.String(), args...); err != nil {
		return fmt.Errorf("写入采样点失败: %w", err)
	}
	return nil
}

// DeleteExpiredSamples 删除早于 before 的采样点，返回删除行数。
func (s *Store) DeleteExpiredSamples(before time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM sample WHERE ts < ?`, utc(before))
	if err != nil {
		return 0, fmt.Errorf("清理过期采样点失败: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, nil
	}
	return n, nil
}

// ListSamples 返回指定任务的采样点（按时间升序，可按 slave 过滤）。
func (s *Store) ListSamples(taskID, slaveID string, since time.Time, limit int) ([]SampleRow, error) {
	query := `SELECT task_id, slave_id, ts, target_concurrency, actual_concurrency,
		attempts_total, attempts_failed, completed_ok, upload_bps, download_bps,
		cpu_percent, mem_used_bytes, disk_read_bps, disk_write_bps, nic_rx_bps, nic_tx_bps,
		p50_ms, p95_ms, p99_ms, global_p50_ms, global_p95_ms, global_p99_ms,
		limit_reason, os_detail_json
		FROM sample WHERE task_id=?`
	args := []any{taskID}
	if slaveID != "" {
		query += ` AND slave_id=?`
		args = append(args, slaveID)
	}
	if !since.IsZero() {
		query += ` AND ts>=?`
		args = append(args, utc(since))
	}
	query += ` ORDER BY ts ASC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询采样点失败: %w", err)
	}
	defer rows.Close()

	var out []SampleRow
	for rows.Next() {
		var row SampleRow
		var osDetailRaw string
		if err := rows.Scan(&row.TaskID, &row.SlaveID, &row.TS, &row.TargetConcurrency,
			&row.ActualConcurrency, &row.AttemptsTotal, &row.AttemptsFailed, &row.CompletedOK,
			&row.UploadBps, &row.DownloadBps, &row.CPUPercent, &row.MemUsedBytes,
			&row.DiskReadBps, &row.DiskWriteBps, &row.NICRxBps, &row.NICTxBps,
			&row.P50Ms, &row.P95Ms, &row.P99Ms,
			&row.GlobalP50Ms, &row.GlobalP95Ms, &row.GlobalP99Ms,
			&row.LimitReason, &osDetailRaw); err != nil {
			return nil, fmt.Errorf("扫描采样点失败: %w", err)
		}
		row.TS = row.TS.UTC()
		row.OSDetail = decodeJSONMap(osDetailRaw)
		out = append(out, row)
	}
	return out, rows.Err()
}

// decodeJSONMap 解析 JSON 对象；空/损坏时返回 nil（不破坏历史库）。
func decodeJSONMap(raw string) map[string]any {
	if raw == "" || raw == "{}" || raw == "null" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

// CountSamples 返回指定任务的采样点数量。
func (s *Store) CountSamples(taskID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sample WHERE task_id=?`, taskID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("统计采样点失败: %w", err)
	}
	return n, nil
}
