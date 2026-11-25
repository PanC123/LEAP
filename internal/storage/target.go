package storage

import (
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/PanC123/LEAP/internal/crypt"
)

// TargetRow 是目标配置表的一行。
type TargetRow struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	BaseURL      string    `json:"base_url"`
	RepoPath     string    `json:"repo_path"`
	CredentialID string    `json:"credential_id"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// UpsertTarget 写入或更新目标配置。
func (s *Store) UpsertTarget(row TargetRow) error {
	_, err := s.db.Exec(`
		INSERT INTO target (id, name, base_url, repo_path, credential_id, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, base_url=excluded.base_url, repo_path=excluded.repo_path,
			credential_id=excluded.credential_id, updated_at=excluded.updated_at`,
		row.ID, row.Name, row.BaseURL, row.RepoPath, nullIfEmpty(row.CredentialID),
		utc(row.CreatedAt), utc(row.UpdatedAt))
	if err != nil {
		return fmt.Errorf("写入目标失败: %w", err)
	}
	return nil
}

// GetTarget 按 ID 读取目标配置。
func (s *Store) GetTarget(id string) (TargetRow, error) {
	row := TargetRow{}
	var credentialID sql.NullString
	err := s.db.QueryRow(`
		SELECT id, name, base_url, repo_path, credential_id, created_at, updated_at
		FROM target WHERE id = ?`, id).
		Scan(&row.ID, &row.Name, &row.BaseURL, &row.RepoPath, &credentialID,
			&row.CreatedAt, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TargetRow{}, fmt.Errorf("%w: target %s", ErrNotFound, id)
	}
	if err != nil {
		return TargetRow{}, fmt.Errorf("读取目标失败: %w", err)
	}
	row.CreatedAt = row.CreatedAt.UTC()
	row.UpdatedAt = row.UpdatedAt.UTC()
	row.CredentialID = credentialID.String
	return row, nil
}

// ListTargets 返回全部目标配置。
func (s *Store) ListTargets() ([]TargetRow, error) {
	rows, err := s.db.Query(`
		SELECT id, name, base_url, repo_path, credential_id, created_at, updated_at
		FROM target ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("查询目标列表失败: %w", err)
	}
	defer rows.Close()

	var out []TargetRow
	for rows.Next() {
		var row TargetRow
		var credentialID sql.NullString
		if err := rows.Scan(&row.ID, &row.Name, &row.BaseURL, &row.RepoPath, &credentialID,
			&row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, fmt.Errorf("扫描目标行失败: %w", err)
		}
		row.CreatedAt = row.CreatedAt.UTC()
		row.UpdatedAt = row.UpdatedAt.UTC()
		row.CredentialID = credentialID.String
		out = append(out, row)
	}
	return out, rows.Err()
}

// DeleteTarget 删除目标配置。
func (s *Store) DeleteTarget(id string) error {
	if _, err := s.db.Exec(`DELETE FROM target WHERE id=?`, id); err != nil {
		return fmt.Errorf("删除目标失败: %w", err)
	}
	return nil
}

// DefaultSettings 是全局设置的缺省值（首次启动写入，已存在的不覆盖）。
var DefaultSettings = map[string]string{
	"ramp_seconds":            "30",
	"sample_retention_hours":  "48",
	"report_interval_ms":      "1000",
	"session_ttl_hours":       "12",
	"stop_timeout_seconds":    "30",
	"offline_timeout_seconds": "15",
	// bandwidth_limit_bps 是全局缺省标称带宽（bit/s，默认 1Gbps）。
	// slave 侧的带宽限流按「该值的 80%」触发（共识 §7.11）；
	// 单个 slave 可在 slave 表里覆盖（覆盖值 > 0 时生效，0 = 继承本缺省）。
	"bandwidth_limit_bps": "1000000000",
	// request_log_enabled=1 时 slave 上报每条请求明细；默认关闭，避免高 RPS 存储膨胀。
	"request_log_enabled": "0",
	// Maven 录制/回放环境。
	"mvn_path":  "mvn",
	"java_home": "",
}

// EnsureDefaults 写入缺省设置（已存在的键不覆盖）。
func (s *Store) EnsureDefaults() error {
	for key, value := range DefaultSettings {
		if _, err := s.GetSetting(key); err == nil {
			continue
		}
		if err := s.SetSetting(key, value); err != nil {
			return err
		}
	}
	return nil
}

// GetSetting 读取设置项；不存在时返回 ErrNotFound。
func (s *Store) GetSetting(key string) (string, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM setting WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: setting %s", ErrNotFound, key)
	}
	if err != nil {
		return "", fmt.Errorf("读取设置失败: %w", err)
	}
	return value, nil
}

// SetSetting 写入设置项。
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`
		INSERT INTO setting (key, value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("写入设置失败: %w", err)
	}
	return nil
}

// AllSettings 返回全部设置项。
func (s *Store) AllSettings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM setting`)
	if err != nil {
		return nil, fmt.Errorf("查询设置失败: %w", err)
	}
	defer rows.Close()

	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("扫描设置行失败: %w", err)
		}
		out[k] = v
	}
	return out, rows.Err()
}

// GetOrCreateRandom 返回指定键的随机十六进制值；不存在时生成并落库。
func (s *Store) GetOrCreateRandom(key string, n int) ([]byte, error) {
	value, err := s.GetSetting(key)
	if err == nil && value != "" {
		raw, decErr := hex.DecodeString(value)
		if decErr == nil {
			return raw, nil
		}
	}
	raw, err := crypt.RandomBytes(n)
	if err != nil {
		return nil, err
	}
	if err := s.SetSetting(key, hex.EncodeToString(raw)); err != nil {
		return nil, err
	}
	return raw, nil
}
