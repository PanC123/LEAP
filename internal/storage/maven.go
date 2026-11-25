package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// MavenRecording 是一次 Maven 依赖录制的元数据。
type MavenRecording struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Domain       string    `json:"domain"`
	Source       string    `json:"source"` // pom|gavc|import
	Status       string    `json:"status"` // recording|ready|failed
	RequestCount int       `json:"request_count"`
	Error        string    `json:"error"`
	FilePath     string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// UpsertMavenRecording 写入/更新录制元数据。
func (s *Store) UpsertMavenRecording(row MavenRecording) error {
	_, err := s.db.Exec(`
		INSERT INTO maven_recording
			(id, name, domain, source, status, request_count, error, file_path, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, domain=excluded.domain, source=excluded.source,
			status=excluded.status, request_count=excluded.request_count, error=excluded.error,
			file_path=excluded.file_path, updated_at=excluded.updated_at`,
		row.ID, row.Name, row.Domain, row.Source, row.Status, row.RequestCount, row.Error,
		row.FilePath, utc(row.CreatedAt), utc(row.UpdatedAt))
	if err != nil {
		return fmt.Errorf("写入 Maven 录制失败: %w", err)
	}
	return nil
}

// GetMavenRecording 读取一条录制元数据。
func (s *Store) GetMavenRecording(id string) (MavenRecording, error) {
	var row MavenRecording
	err := s.db.QueryRow(`
		SELECT id, name, domain, source, status, request_count, error, file_path, created_at, updated_at
		FROM maven_recording WHERE id=?`, id).
		Scan(&row.ID, &row.Name, &row.Domain, &row.Source, &row.Status, &row.RequestCount,
			&row.Error, &row.FilePath, &row.CreatedAt, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MavenRecording{}, fmt.Errorf("%w: maven_recording %s", ErrNotFound, id)
	}
	if err != nil {
		return MavenRecording{}, fmt.Errorf("读取 Maven 录制失败: %w", err)
	}
	row.CreatedAt = row.CreatedAt.UTC()
	row.UpdatedAt = row.UpdatedAt.UTC()
	return row, nil
}

// ListMavenRecordings 返回录制列表（最新在前）。
func (s *Store) ListMavenRecordings() ([]MavenRecording, error) {
	rows, err := s.db.Query(`
		SELECT id, name, domain, source, status, request_count, error, file_path, created_at, updated_at
		FROM maven_recording ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("查询 Maven 录制失败: %w", err)
	}
	defer rows.Close()
	var out []MavenRecording
	for rows.Next() {
		var row MavenRecording
		if err := rows.Scan(&row.ID, &row.Name, &row.Domain, &row.Source, &row.Status,
			&row.RequestCount, &row.Error, &row.FilePath, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, err
		}
		row.CreatedAt = row.CreatedAt.UTC()
		row.UpdatedAt = row.UpdatedAt.UTC()
		out = append(out, row)
	}
	return out, rows.Err()
}

// DeleteMavenRecording 删除录制元数据。
func (s *Store) DeleteMavenRecording(id string) error {
	if _, err := s.db.Exec(`DELETE FROM maven_recording WHERE id=?`, id); err != nil {
		return fmt.Errorf("删除 Maven 录制失败: %w", err)
	}
	return nil
}
