package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/PanC123/LEAP/internal/metrics"
)

// TaskRow 是任务表的一行。
type TaskRow struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Kind                string     `json:"kind"`
	Status              string     `json:"status"`
	TargetID            string     `json:"target_id"`
	ScenarioJSON        string     `json:"scenario_json"`
	TargetConcurrency   int        `json:"target_concurrency"`
	RampSeconds         int        `json:"ramp_seconds"`
	FileSize            int64      `json:"file_size"`
	FileCount           int        `json:"file_count"`
	UploadPercent       int        `json:"upload_percent"`
	BaselineTargetsJSON string     `json:"baseline_targets_json"`
	BaselineIterations  int        `json:"baseline_iterations"`
	Error               string     `json:"error"`
	CreatedAt           time.Time  `json:"created_at"`
	StartedAt           *time.Time `json:"started_at"`
	EndedAt             *time.Time `json:"ended_at"`
}

// TaskSlaveRow 是任务从属 slave 记录。
type TaskSlaveRow struct {
	TaskID     string `json:"task_id"`
	SlaveID    string `json:"slave_id"`
	Weight     int    `json:"weight"`
	Quota      int    `json:"quota"`
	CmdVersion uint64 `json:"cmd_version"`
	CmdAck     uint64 `json:"cmd_ack"`
	Confirmed  bool   `json:"confirmed"`
}

// TaskSummary 是任务汇总（永久保留）。
type TaskSummary struct {
	TaskID            string                  `json:"task_id"`
	Status            string                  `json:"status"`
	StartedAt         *time.Time              `json:"started_at"`
	EndedAt           *time.Time              `json:"ended_at"`
	DurationSec       float64                 `json:"duration_sec"`
	TargetConcurrency int                     `json:"target_concurrency"`
	PeakConcurrency   int                     `json:"peak_concurrency"`
	AttemptsTotal     uint64                  `json:"attempts_total"`
	AttemptsFailed    uint64                  `json:"attempts_failed"`
	CompletedOK       uint64                  `json:"completed_ok"`
	CompletedAborted  uint64                  `json:"completed_aborted"`
	BytesUploaded     uint64                  `json:"bytes_uploaded"`
	BytesDownloaded   uint64                  `json:"bytes_downloaded"`
	UploadBPS         float64                 `json:"upload_bps"`   // 上传带宽（bit/s）
	DownloadBPS       float64                 `json:"download_bps"` // 下载带宽（bit/s）
	TotalBPS          float64                 `json:"total_bps"`    // 总带宽（bit/s）
	P50Ms             float64                 `json:"p50_ms"`
	P95Ms             float64                 `json:"p95_ms"`
	P99Ms             float64                 `json:"p99_ms"`
	P999Ms            float64                 `json:"p999_ms"`
	MaxMs             float64                 `json:"max_ms"`
	Redirect          metrics.LatencySnapshot `json:"redirect"` // 重定向跳的独立分位快照（count/p50/p95/p99/p999/max）
	StatusCodes       map[string]uint64       `json:"status_codes"`
	SlavesConfirmed   int                     `json:"slaves_confirmed"`
	SlavesTimedOut    int                     `json:"slaves_timed_out"`
	CreatedAt         time.Time               `json:"created_at"`

	// Slaves 是各 slave 的汇总（落库时逐条写入 task_summary_slave）。
	Slaves []TaskSummarySlave
}

// TaskSummarySlave 是单 slave 的汇总。
type TaskSummarySlave struct {
	TaskID           string            `json:"task_id"`
	SlaveID          string            `json:"slave_id"`
	Confirmed        bool              `json:"confirmed"`
	AttemptsTotal    uint64            `json:"attempts_total"`
	AttemptsFailed   uint64            `json:"attempts_failed"`
	CompletedOK      uint64            `json:"completed_ok"`
	CompletedAborted uint64            `json:"completed_aborted"`
	BytesUploaded    uint64            `json:"bytes_uploaded"`
	BytesDownloaded  uint64            `json:"bytes_downloaded"`
	P50Ms            float64           `json:"p50_ms"`
	P95Ms            float64           `json:"p95_ms"`
	P99Ms            float64           `json:"p99_ms"`
	StatusCodes      map[string]uint64 `json:"status_codes"`
}

// UpsertTask 写入或更新任务。
func (s *Store) UpsertTask(row TaskRow) error {
	_, err := s.db.Exec(`
		INSERT INTO task (id, name, kind, status, target_id, scenario_json, target_concurrency,
		                  ramp_seconds, file_size, file_count, upload_percent,
		                  baseline_targets_json, baseline_iterations, error,
		                  created_at, started_at, ended_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, kind=excluded.kind, status=excluded.status,
			target_id=excluded.target_id, scenario_json=excluded.scenario_json,
			target_concurrency=excluded.target_concurrency, ramp_seconds=excluded.ramp_seconds,
			file_size=excluded.file_size, file_count=excluded.file_count,
			upload_percent=excluded.upload_percent,
			baseline_targets_json=excluded.baseline_targets_json,
			baseline_iterations=excluded.baseline_iterations, error=excluded.error,
			started_at=excluded.started_at, ended_at=excluded.ended_at`,
		row.ID, row.Name, row.Kind, row.Status, nullIfEmpty(row.TargetID), row.ScenarioJSON,
		row.TargetConcurrency, row.RampSeconds, row.FileSize, row.FileCount, row.UploadPercent,
		row.BaselineTargetsJSON, row.BaselineIterations, row.Error,
		utc(row.CreatedAt), nullTime(row.StartedAt), nullTime(row.EndedAt))
	if err != nil {
		return fmt.Errorf("写入任务失败: %w", err)
	}
	return nil
}

// GetTask 按 ID 读取任务。
func (s *Store) GetTask(id string) (TaskRow, error) {
	row := TaskRow{}
	var targetID sql.NullString
	err := s.db.QueryRow(`
		SELECT id, name, kind, status, target_id, scenario_json, target_concurrency,
		       ramp_seconds, file_size, file_count, upload_percent, baseline_targets_json,
		       baseline_iterations, error, created_at, started_at, ended_at
		FROM task WHERE id = ?`, id).
		Scan(&row.ID, &row.Name, &row.Kind, &row.Status, &targetID, &row.ScenarioJSON,
			&row.TargetConcurrency, &row.RampSeconds, &row.FileSize, &row.FileCount,
			&row.UploadPercent, &row.BaselineTargetsJSON, &row.BaselineIterations,
			&row.Error, &row.CreatedAt, &row.StartedAt, &row.EndedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskRow{}, fmt.Errorf("%w: task %s", ErrNotFound, id)
	}
	if err != nil {
		return TaskRow{}, fmt.Errorf("读取任务失败: %w", err)
	}
	row.CreatedAt = row.CreatedAt.UTC()
	row.StartedAt = normTimePtr(row.StartedAt)
	row.EndedAt = normTimePtr(row.EndedAt)
	row.TargetID = targetID.String
	return row, nil
}

// ListTasks 返回任务列表（按创建时间倒序，可按状态过滤）。
func (s *Store) ListTasks(status string, limit int) ([]TaskRow, error) {
	query := `
		SELECT id, name, kind, status, target_id, scenario_json, target_concurrency,
		       ramp_seconds, file_size, file_count, upload_percent, baseline_targets_json,
		       baseline_iterations, error, created_at, started_at, ended_at
		FROM task`
	args := []any{}
	if status != "" {
		query += ` WHERE status=?`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询任务列表失败: %w", err)
	}
	defer rows.Close()

	var out []TaskRow
	for rows.Next() {
		var row TaskRow
		var targetID sql.NullString
		if err := rows.Scan(&row.ID, &row.Name, &row.Kind, &row.Status, &targetID,
			&row.ScenarioJSON, &row.TargetConcurrency, &row.RampSeconds, &row.FileSize,
			&row.FileCount, &row.UploadPercent, &row.BaselineTargetsJSON,
			&row.BaselineIterations, &row.Error, &row.CreatedAt, &row.StartedAt,
			&row.EndedAt); err != nil {
			return nil, fmt.Errorf("扫描任务行失败: %w", err)
		}
		row.CreatedAt = row.CreatedAt.UTC()
		row.StartedAt = normTimePtr(row.StartedAt)
		row.EndedAt = normTimePtr(row.EndedAt)
		row.TargetID = targetID.String
		out = append(out, row)
	}
	return out, rows.Err()
}

// UpdateTaskConcurrency 更新任务的目标并发与过渡时长（调并发后落库）。
func (s *Store) UpdateTaskConcurrency(id string, target, rampSeconds int) error {
	if _, err := s.db.Exec(`UPDATE task SET target_concurrency=?, ramp_seconds=? WHERE id=?`,
		target, rampSeconds, id); err != nil {
		return fmt.Errorf("更新任务并发失败: %w", err)
	}
	return nil
}

// UpdateTaskStatus 更新任务状态与起止时间。
func (s *Store) UpdateTaskStatus(id, status string, startedAt, endedAt *time.Time) error {
	_, err := s.db.Exec(`UPDATE task SET status=?, started_at=COALESCE(?, started_at), ended_at=COALESCE(?, ended_at) WHERE id=?`,
		status, nullTime(startedAt), nullTime(endedAt), id)
	if err != nil {
		return fmt.Errorf("更新任务状态失败: %w", err)
	}
	return nil
}

// DeleteTask 删除任务（级联删除从属记录与汇总）。
func (s *Store) DeleteTask(id string) error {
	// 级联删除该任务的全部关联数据，避免留下孤儿行
	// （采样点与汇总若残留，会持续占用空间并让「清理数据」的统计失真）。
	return s.Tx(func(tx *sqlTx) error {
		for _, stmt := range []string{
			`DELETE FROM sample WHERE task_id=?`,
			`DELETE FROM task_summary WHERE task_id=?`,
			`DELETE FROM task_summary_slave WHERE task_id=?`,
			`DELETE FROM task_slave WHERE task_id=?`,
			`DELETE FROM task WHERE id=?`,
		} {
			if _, err := tx.Exec(stmt, id); err != nil {
				return fmt.Errorf("删除任务关联数据失败: %w", err)
			}
		}
		return nil
	})
}

// CleanupTasksBefore 删除早于 before 的任务及其全部关联数据，返回删除的任务数。
//
// 用于「系统设置 → 清理数据」：保留指定时长的历史，其余连同采样点一起清掉。
func (s *Store) CleanupTasksBefore(before time.Time) (int64, error) {
	rows, err := s.db.Query(`SELECT id FROM task WHERE created_at < ?`, utc(before))
	if err != nil {
		return 0, fmt.Errorf("查询待清理任务失败: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, fmt.Errorf("扫描待清理任务失败: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	var n int64
	for _, id := range ids {
		if err := s.DeleteTask(id); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// UpsertTaskSlave 写入或更新任务从属 slave 记录。
func (s *Store) UpsertTaskSlave(row TaskSlaveRow) error {
	confirmed := 0
	if row.Confirmed {
		confirmed = 1
	}
	_, err := s.db.Exec(`
		INSERT INTO task_slave (task_id, slave_id, weight, quota, cmd_version, cmd_ack, confirmed)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(task_id, slave_id) DO UPDATE SET
			weight=excluded.weight, quota=excluded.quota, cmd_version=excluded.cmd_version,
			cmd_ack=excluded.cmd_ack, confirmed=excluded.confirmed`,
		row.TaskID, row.SlaveID, row.Weight, row.Quota, row.CmdVersion, row.CmdAck, confirmed)
	if err != nil {
		return fmt.Errorf("写入任务从属记录失败: %w", err)
	}
	return nil
}

// ListTaskSlaves 返回任务从属 slave 记录。
func (s *Store) ListTaskSlaves(taskID string) ([]TaskSlaveRow, error) {
	rows, err := s.db.Query(`
		SELECT task_id, slave_id, weight, quota, cmd_version, cmd_ack, confirmed
		FROM task_slave WHERE task_id=? ORDER BY slave_id ASC`, taskID)
	if err != nil {
		return nil, fmt.Errorf("查询任务从属记录失败: %w", err)
	}
	defer rows.Close()

	var out []TaskSlaveRow
	for rows.Next() {
		var row TaskSlaveRow
		var confirmed int
		if err := rows.Scan(&row.TaskID, &row.SlaveID, &row.Weight, &row.Quota,
			&row.CmdVersion, &row.CmdAck, &confirmed); err != nil {
			return nil, fmt.Errorf("扫描任务从属记录失败: %w", err)
		}
		row.Confirmed = confirmed == 1
		out = append(out, row)
	}
	return out, rows.Err()
}

// UpsertTaskSummary 写入任务汇总。
func (s *Store) UpsertTaskSummary(sum TaskSummary) error {
	_, err := s.db.Exec(`
		INSERT INTO task_summary (task_id, status, started_at, ended_at, duration_sec,
			target_concurrency, peak_concurrency, attempts_total, attempts_failed,
			completed_ok, completed_aborted, bytes_uploaded, bytes_downloaded,
			upload_bps, download_bps, total_bps, p50_ms, p95_ms, p99_ms, p999_ms, max_ms,
			redirect_json, status_codes_json, slaves_confirmed, slaves_timed_out, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(task_id) DO UPDATE SET
			status=excluded.status, started_at=excluded.started_at, ended_at=excluded.ended_at,
			duration_sec=excluded.duration_sec, target_concurrency=excluded.target_concurrency,
			peak_concurrency=excluded.peak_concurrency, attempts_total=excluded.attempts_total,
			attempts_failed=excluded.attempts_failed, completed_ok=excluded.completed_ok,
			completed_aborted=excluded.completed_aborted, bytes_uploaded=excluded.bytes_uploaded,
			bytes_downloaded=excluded.bytes_downloaded, upload_bps=excluded.upload_bps,
			download_bps=excluded.download_bps, total_bps=excluded.total_bps,
			p50_ms=excluded.p50_ms, p95_ms=excluded.p95_ms, p99_ms=excluded.p99_ms,
			p999_ms=excluded.p999_ms, max_ms=excluded.max_ms,
			redirect_json=excluded.redirect_json,
			status_codes_json=excluded.status_codes_json, slaves_confirmed=excluded.slaves_confirmed,
			slaves_timed_out=excluded.slaves_timed_out`,
		sum.TaskID, sum.Status, nullTime(sum.StartedAt), nullTime(sum.EndedAt), sum.DurationSec,
		sum.TargetConcurrency, sum.PeakConcurrency, sum.AttemptsTotal, sum.AttemptsFailed,
		sum.CompletedOK, sum.CompletedAborted, sum.BytesUploaded, sum.BytesDownloaded,
		sum.UploadBPS, sum.DownloadBPS, sum.TotalBPS, sum.P50Ms, sum.P95Ms, sum.P99Ms,
		sum.P999Ms, sum.MaxMs, marshalJSON(sum.Redirect), jsonString(sum.StatusCodes), sum.SlavesConfirmed,
		sum.SlavesTimedOut, utc(sum.CreatedAt))
	if err != nil {
		return fmt.Errorf("写入任务汇总失败: %w", err)
	}
	return nil
}

// GetTaskSummary 读取任务汇总。
func (s *Store) GetTaskSummary(taskID string) (TaskSummary, error) {
	sum := TaskSummary{}
	var statusCodes, redirectRaw string
	err := s.db.QueryRow(`
		SELECT task_id, status, started_at, ended_at, duration_sec, target_concurrency,
		       peak_concurrency, attempts_total, attempts_failed, completed_ok, completed_aborted,
		       bytes_uploaded, bytes_downloaded, upload_bps, download_bps, total_bps,
		       p50_ms, p95_ms, p99_ms, p999_ms, max_ms, redirect_json, status_codes_json,
		       slaves_confirmed, slaves_timed_out, created_at
		FROM task_summary WHERE task_id=?`, taskID).
		Scan(&sum.TaskID, &sum.Status, &sum.StartedAt, &sum.EndedAt, &sum.DurationSec,
			&sum.TargetConcurrency, &sum.PeakConcurrency, &sum.AttemptsTotal, &sum.AttemptsFailed,
			&sum.CompletedOK, &sum.CompletedAborted, &sum.BytesUploaded, &sum.BytesDownloaded,
			&sum.UploadBPS, &sum.DownloadBPS, &sum.TotalBPS, &sum.P50Ms, &sum.P95Ms,
			&sum.P99Ms, &sum.P999Ms, &sum.MaxMs, &redirectRaw, &statusCodes, &sum.SlavesConfirmed,
			&sum.SlavesTimedOut, &sum.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskSummary{}, fmt.Errorf("%w: task_summary %s", ErrNotFound, taskID)
	}
	if err != nil {
		return TaskSummary{}, fmt.Errorf("读取任务汇总失败: %w", err)
	}
	sum.Redirect = decodeRedirect(redirectRaw)
	sum.StatusCodes = parseJSONUint64Map(statusCodes)
	sum.StartedAt = normTimePtr(sum.StartedAt)
	sum.EndedAt = normTimePtr(sum.EndedAt)
	sum.CreatedAt = sum.CreatedAt.UTC()
	return sum, nil
}

// ListActiveTasksByKind 返回指定场景类型下处于运行中/停止中的任务。
//
// 用于「运行中的任务」面板按测试类型隔离：
// 拨测页只看到拨测任务，并发压测页只看到压测任务 —— 不能串。
func (s *Store) ListActiveTasksByKind(kind string) ([]TaskRow, error) {
	query := `
		SELECT id, name, kind, status, target_id, scenario_json, target_concurrency,
		       ramp_seconds, file_size, file_count, upload_percent, baseline_targets_json,
		       baseline_iterations, error, created_at, started_at, ended_at
		FROM task
		WHERE status IN (?, ?)
		ORDER BY created_at DESC`
	args := []any{"running", "stopping"}
	if kind != "" {
		// 兼容原有「按类型隔离」的调用；kind 为空表示查全局（单任务保护用）。
		query = `
		SELECT id, name, kind, status, target_id, scenario_json, target_concurrency,
		       ramp_seconds, file_size, file_count, upload_percent, baseline_targets_json,
		       baseline_iterations, error, created_at, started_at, ended_at
		FROM task
		WHERE kind=? AND status IN (?, ?)
		ORDER BY created_at DESC`
		args = []any{kind, "running", "stopping"}
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询运行中任务失败: %w", err)
	}
	defer rows.Close()

	var out []TaskRow
	for rows.Next() {
		var row TaskRow
		var targetID sql.NullString
		if err := rows.Scan(&row.ID, &row.Name, &row.Kind, &row.Status, &targetID,
			&row.ScenarioJSON, &row.TargetConcurrency, &row.RampSeconds, &row.FileSize,
			&row.FileCount, &row.UploadPercent, &row.BaselineTargetsJSON,
			&row.BaselineIterations, &row.Error, &row.CreatedAt, &row.StartedAt,
			&row.EndedAt); err != nil {
			return nil, fmt.Errorf("扫描运行中任务失败: %w", err)
		}
		if targetID.Valid {
			row.TargetID = targetID.String
		}
		row.CreatedAt = row.CreatedAt.UTC()
		row.StartedAt = normTimePtr(row.StartedAt)
		row.EndedAt = normTimePtr(row.EndedAt)
		out = append(out, row)
	}
	return out, rows.Err()
}

// ListTaskSummaries 返回任务汇总列表。
func (s *Store) ListTaskSummaries(limit int) ([]TaskSummary, error) {
	rows, err := s.db.Query(`
		SELECT task_id, status, started_at, ended_at, duration_sec, target_concurrency,
		       peak_concurrency, attempts_total, attempts_failed, completed_ok, completed_aborted,
		       bytes_uploaded, bytes_downloaded, upload_bps, download_bps, total_bps,
		       p50_ms, p95_ms, p99_ms, p999_ms, max_ms, redirect_json, status_codes_json,
		       slaves_confirmed, slaves_timed_out, created_at
		FROM task_summary ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("查询任务汇总失败: %w", err)
	}
	defer rows.Close()

	var out []TaskSummary
	for rows.Next() {
		var sum TaskSummary
		var statusCodes, redirectRaw string
		if err := rows.Scan(&sum.TaskID, &sum.Status, &sum.StartedAt, &sum.EndedAt,
			&sum.DurationSec, &sum.TargetConcurrency, &sum.PeakConcurrency, &sum.AttemptsTotal,
			&sum.AttemptsFailed, &sum.CompletedOK, &sum.CompletedAborted, &sum.BytesUploaded,
			&sum.BytesDownloaded, &sum.UploadBPS, &sum.DownloadBPS, &sum.TotalBPS,
			&sum.P50Ms, &sum.P95Ms, &sum.P99Ms, &sum.P999Ms, &sum.MaxMs, &redirectRaw, &statusCodes,
			&sum.SlavesConfirmed, &sum.SlavesTimedOut, &sum.CreatedAt); err != nil {
			return nil, fmt.Errorf("扫描任务汇总失败: %w", err)
		}
		sum.Redirect = decodeRedirect(redirectRaw)
		sum.StatusCodes = parseJSONUint64Map(statusCodes)
		sum.StartedAt = normTimePtr(sum.StartedAt)
		sum.EndedAt = normTimePtr(sum.EndedAt)
		sum.CreatedAt = sum.CreatedAt.UTC()
		out = append(out, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// UpsertTaskSummarySlave 写入单 slave 汇总。
func (s *Store) UpsertTaskSummarySlave(row TaskSummarySlave) error {
	confirmed := 0
	if row.Confirmed {
		confirmed = 1
	}
	_, err := s.db.Exec(`
		INSERT INTO task_summary_slave (task_id, slave_id, confirmed, attempts_total, attempts_failed,
			completed_ok, completed_aborted, bytes_uploaded, bytes_downloaded,
			p50_ms, p95_ms, p99_ms, status_codes_json)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(task_id, slave_id) DO UPDATE SET
			confirmed=excluded.confirmed, attempts_total=excluded.attempts_total,
			attempts_failed=excluded.attempts_failed, completed_ok=excluded.completed_ok,
			completed_aborted=excluded.completed_aborted, bytes_uploaded=excluded.bytes_uploaded,
			bytes_downloaded=excluded.bytes_downloaded, p50_ms=excluded.p50_ms,
			p95_ms=excluded.p95_ms, p99_ms=excluded.p99_ms,
			status_codes_json=excluded.status_codes_json`,
		row.TaskID, row.SlaveID, confirmed, row.AttemptsTotal, row.AttemptsFailed,
		row.CompletedOK, row.CompletedAborted, row.BytesUploaded, row.BytesDownloaded,
		row.P50Ms, row.P95Ms, row.P99Ms, jsonString(row.StatusCodes))
	if err != nil {
		return fmt.Errorf("写入单 slave 汇总失败: %w", err)
	}
	return nil
}

// ListTaskSummarySlaves 返回单 slave 汇总列表。
func (s *Store) ListTaskSummarySlaves(taskID string) ([]TaskSummarySlave, error) {
	rows, err := s.db.Query(`
		SELECT task_id, slave_id, confirmed, attempts_total, attempts_failed, completed_ok,
		       completed_aborted, bytes_uploaded, bytes_downloaded, p50_ms, p95_ms, p99_ms,
		       status_codes_json
		FROM task_summary_slave WHERE task_id=? ORDER BY slave_id ASC`, taskID)
	if err != nil {
		return nil, fmt.Errorf("查询单 slave 汇总失败: %w", err)
	}
	defer rows.Close()

	var out []TaskSummarySlave
	for rows.Next() {
		var row TaskSummarySlave
		var confirmed int
		var statusCodes string
		if err := rows.Scan(&row.TaskID, &row.SlaveID, &confirmed, &row.AttemptsTotal,
			&row.AttemptsFailed, &row.CompletedOK, &row.CompletedAborted, &row.BytesUploaded,
			&row.BytesDownloaded, &row.P50Ms, &row.P95Ms, &row.P99Ms, &statusCodes); err != nil {
			return nil, fmt.Errorf("扫描单 slave 汇总失败: %w", err)
		}
		row.Confirmed = confirmed == 1
		row.StatusCodes = parseJSONUint64Map(statusCodes)
		out = append(out, row)
	}
	return out, rows.Err()
}

// decodeRedirect 解析重定向分位 JSON；空/损坏时返回零值（不破坏历史库）。
func decodeRedirect(raw string) metrics.LatencySnapshot {
	if raw == "" || raw == "{}" {
		return metrics.LatencySnapshot{}
	}
	var snap metrics.LatencySnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return metrics.LatencySnapshot{}
	}
	return snap
}

// marshalJSON 序列化任意结构为 JSON 字符串。
func marshalJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(raw)
}
