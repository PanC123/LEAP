package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ArtifactRecording 是一次通用制品（npm/pip/docker）录制的元数据。
type ArtifactRecording struct {
	ID           string    `json:"id"`
	Tool         string    `json:"tool"`
	Name         string    `json:"name"`
	Domain       string    `json:"domain"`
	Source       string    `json:"source"`
	Status       string    `json:"status"` // recording|ready|failed
	RequestCount int       `json:"request_count"`
	Error        string    `json:"error"`
	FilePath     string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// UpsertArtifactRecording 写入/更新录制元数据。
func (s *Store) UpsertArtifactRecording(row ArtifactRecording) error {
	_, err := s.db.Exec(`
		INSERT INTO artifact_recording
			(id, tool, name, domain, source, status, request_count, error, file_path, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			tool=excluded.tool, name=excluded.name, domain=excluded.domain,
			source=excluded.source, status=excluded.status, request_count=excluded.request_count,
			error=excluded.error, file_path=excluded.file_path, updated_at=excluded.updated_at`,
		row.ID, row.Tool, row.Name, row.Domain, row.Source, row.Status, row.RequestCount,
		row.Error, row.FilePath, utc(row.CreatedAt), utc(row.UpdatedAt))
	if err != nil {
		return fmt.Errorf("写入制品录制失败: %w", err)
	}
	return nil
}

// GetArtifactRecording 读取一条录制元数据。
func (s *Store) GetArtifactRecording(id string) (ArtifactRecording, error) {
	var row ArtifactRecording
	err := s.db.QueryRow(`
		SELECT id, tool, name, domain, source, status, request_count, error, file_path, created_at, updated_at
		FROM artifact_recording WHERE id=?`, id).
		Scan(&row.ID, &row.Tool, &row.Name, &row.Domain, &row.Source, &row.Status,
			&row.RequestCount, &row.Error, &row.FilePath, &row.CreatedAt, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ArtifactRecording{}, fmt.Errorf("%w: artifact_recording %s", ErrNotFound, id)
	}
	if err != nil {
		return ArtifactRecording{}, fmt.Errorf("读取制品录制失败: %w", err)
	}
	row.CreatedAt = row.CreatedAt.UTC()
	row.UpdatedAt = row.UpdatedAt.UTC()
	return row, nil
}

// ListArtifactRecordings 返回指定工具的录制列表（最新在前）。
func (s *Store) ListArtifactRecordings(tool string) ([]ArtifactRecording, error) {
	rows, err := s.db.Query(`
		SELECT id, tool, name, domain, source, status, request_count, error, file_path, created_at, updated_at
		FROM artifact_recording WHERE tool=? ORDER BY created_at DESC`, tool)
	if err != nil {
		return nil, fmt.Errorf("查询制品录制失败: %w", err)
	}
	defer rows.Close()
	var out []ArtifactRecording
	for rows.Next() {
		var row ArtifactRecording
		if err := rows.Scan(&row.ID, &row.Tool, &row.Name, &row.Domain, &row.Source, &row.Status,
			&row.RequestCount, &row.Error, &row.FilePath, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, err
		}
		row.CreatedAt = row.CreatedAt.UTC()
		row.UpdatedAt = row.UpdatedAt.UTC()
		out = append(out, row)
	}
	return out, rows.Err()
}

// DeleteArtifactRecording 删除录制元数据。
func (s *Store) DeleteArtifactRecording(id string) error {
	if _, err := s.db.Exec(`DELETE FROM artifact_recording WHERE id=?`, id); err != nil {
		return fmt.Errorf("删除制品录制失败: %w", err)
	}
	return nil
}
