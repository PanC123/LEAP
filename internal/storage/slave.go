package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PanC123/LEAP/internal/crypt"
)

// setting 表中引导码相关的键。
const (
	settingBootstrapToken   = "bootstrap_token"
	settingBootstrapRevoked = "bootstrap_revoked"
)

// SlaveRow 是 slave 注册表的一行。
type SlaveRow struct {
	ID                string     `json:"id"`
	Label             string     `json:"label"`
	Hostname          string     `json:"hostname"`
	Name              string     `json:"name"` // 用户自定义名称（图表图例用）
	OS                string     `json:"os"`
	Arch              string     `json:"arch"`
	Role              string     `json:"role"`
	State             string     `json:"state"`
	TokenHash         string     `json:"-"`
	Weight            int        `json:"weight"`
	BandwidthLimitBps int64      `json:"bandwidth_limit_bps"`
	DiskWatermark     float64    `json:"disk_watermark"`
	CPUCores          int        `json:"cpu_cores"`
	MemTotalBytes     int64      `json:"mem_total_bytes"`
	AgentVersion      string     `json:"agent_version"`
	FirstSeenAt       time.Time  `json:"first_seen_at"`
	LastSeenAt        time.Time  `json:"last_seen_at"`
	TrustedAt         *time.Time `json:"trusted_at"`
	RevokedAt         *time.Time `json:"revoked_at"`
}

// UpsertSlave 写入或更新 slave 行（按 ID 覆盖）。
func (s *Store) UpsertSlave(row SlaveRow) error {
	_, err := s.db.Exec(`
		INSERT INTO slave (id, label, hostname, name, os, arch, role, state, token_hash, weight,
		                   bandwidth_limit_bps, disk_watermark, cpu_cores, mem_total_bytes,
		                   agent_version, first_seen_at, last_seen_at, trusted_at, revoked_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			label=excluded.label, hostname=excluded.hostname, name=excluded.name,
			os=excluded.os, arch=excluded.arch,
			role=excluded.role, state=excluded.state, token_hash=excluded.token_hash,
			weight=excluded.weight, bandwidth_limit_bps=excluded.bandwidth_limit_bps,
			disk_watermark=excluded.disk_watermark, cpu_cores=excluded.cpu_cores,
			mem_total_bytes=excluded.mem_total_bytes, agent_version=excluded.agent_version,
			last_seen_at=excluded.last_seen_at, trusted_at=excluded.trusted_at,
			revoked_at=excluded.revoked_at`,
		row.ID, row.Label, row.Hostname, row.Name, row.OS, row.Arch, row.Role, row.State, row.TokenHash,
		row.Weight, row.BandwidthLimitBps, row.DiskWatermark, row.CPUCores, row.MemTotalBytes,
		row.AgentVersion, utc(row.FirstSeenAt), utc(row.LastSeenAt),
		nullTime(row.TrustedAt), nullTime(row.RevokedAt),
	)
	if err != nil {
		return fmt.Errorf("写入 slave 失败: %w", err)
	}
	return nil
}

// GetSlave 按 ID 读取 slave 行。
func (s *Store) GetSlave(id string) (SlaveRow, error) {
	row := SlaveRow{}
	err := s.db.QueryRow(`
		SELECT id, label, hostname, name, os, arch, role, state, token_hash, weight,
		       bandwidth_limit_bps, disk_watermark, cpu_cores, mem_total_bytes,
		       agent_version, first_seen_at, last_seen_at, trusted_at, revoked_at
		FROM slave WHERE id = ?`, id).
		Scan(&row.ID, &row.Label, &row.Hostname, &row.Name, &row.OS, &row.Arch, &row.Role, &row.State,
			&row.TokenHash, &row.Weight, &row.BandwidthLimitBps, &row.DiskWatermark,
			&row.CPUCores, &row.MemTotalBytes, &row.AgentVersion, &row.FirstSeenAt,
			&row.LastSeenAt, &row.TrustedAt, &row.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SlaveRow{}, fmt.Errorf("%w: slave %s", ErrNotFound, id)
	}
	if err != nil {
		return SlaveRow{}, fmt.Errorf("读取 slave 失败: %w", err)
	}
	row.FirstSeenAt = row.FirstSeenAt.UTC()
	row.LastSeenAt = row.LastSeenAt.UTC()
	row.TrustedAt = normTimePtr(row.TrustedAt)
	row.RevokedAt = normTimePtr(row.RevokedAt)
	return row, nil
}

// ListSlaves 返回全部 slave 行（按接入时间升序）。
func (s *Store) ListSlaves() ([]SlaveRow, error) {
	rows, err := s.db.Query(`
		SELECT id, label, hostname, name, os, arch, role, state, token_hash, weight,
		       bandwidth_limit_bps, disk_watermark, cpu_cores, mem_total_bytes,
		       agent_version, first_seen_at, last_seen_at, trusted_at, revoked_at
		FROM slave ORDER BY first_seen_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("查询 slave 列表失败: %w", err)
	}
	defer rows.Close()

	var out []SlaveRow
	for rows.Next() {
		var row SlaveRow
		if err := rows.Scan(&row.ID, &row.Label, &row.Hostname, &row.Name, &row.OS, &row.Arch, &row.Role,
			&row.State, &row.TokenHash, &row.Weight, &row.BandwidthLimitBps, &row.DiskWatermark,
			&row.CPUCores, &row.MemTotalBytes, &row.AgentVersion, &row.FirstSeenAt,
			&row.LastSeenAt, &row.TrustedAt, &row.RevokedAt); err != nil {
			return nil, fmt.Errorf("扫描 slave 行失败: %w", err)
		}
		row.FirstSeenAt = row.FirstSeenAt.UTC()
		row.LastSeenAt = row.LastSeenAt.UTC()
		row.TrustedAt = normTimePtr(row.TrustedAt)
		row.RevokedAt = normTimePtr(row.RevokedAt)
		out = append(out, row)
	}
	return out, rows.Err()
}

// SetSlaveState 更新 slave 状态（trusted / revoked）。
func (s *Store) SetSlaveState(id, state string, at time.Time) error {
	switch state {
	case "trusted":
		_, err := s.db.Exec(`UPDATE slave SET state=?, trusted_at=?, revoked_at=NULL WHERE id=?`,
			state, utc(at), id)
		if err != nil {
			return fmt.Errorf("更新 slave 状态失败: %w", err)
		}
		return nil
	case "revoked":
		_, err := s.db.Exec(`UPDATE slave SET state=?, revoked_at=? WHERE id=?`, state, utc(at), id)
		if err != nil {
			return fmt.Errorf("更新 slave 状态失败: %w", err)
		}
		return nil
	default:
		_, err := s.db.Exec(`UPDATE slave SET state=? WHERE id=?`, state, id)
		if err != nil {
			return fmt.Errorf("更新 slave 状态失败: %w", err)
		}
		return nil
	}
}

// SetSlaveWeight 更新 slave 权重。
func (s *Store) SetSlaveWeight(id string, weight int) error {
	if weight < 0 {
		weight = 0
	}
	res, err := s.db.Exec(`UPDATE slave SET weight=? WHERE id=?`, weight, id)
	if err != nil {
		return fmt.Errorf("更新 slave 权重失败: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: slave %s", ErrNotFound, id)
	}
	return nil
}

// SetSlaveName 更新 slave 的用户自定义名称（图表图例显示用）。
//
// 传空字符串表示清除自定义名称（前端回落到主机名）。
func (s *Store) SetSlaveName(id string, name string) error {
	name = strings.TrimSpace(name)
	if len(name) > 64 {
		name = name[:64]
	}
	res, err := s.db.Exec(`UPDATE slave SET name=? WHERE id=?`, name, id)
	if err != nil {
		return fmt.Errorf("更新 slave 名称失败: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: slave %s", ErrNotFound, id)
	}
	return nil
}

// SetSlaveSettings 更新 slave 本地设置（带宽上限与磁盘水位）。
func (s *Store) SetSlaveSettings(id string, bandwidthLimitBps uint64, watermark float64) error {
	if watermark <= 0 || watermark > 1 {
		return fmt.Errorf("磁盘水位必须在 (0,1] 区间")
	}
	res, err := s.db.Exec(`UPDATE slave SET bandwidth_limit_bps=?, disk_watermark=? WHERE id=?`,
		int64(bandwidthLimitBps), watermark, id)
	if err != nil {
		return fmt.Errorf("更新 slave 设置失败: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: slave %s", ErrNotFound, id)
	}
	return nil
}

// TouchSlave 更新最后上报时间。
func (s *Store) TouchSlave(id string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE slave SET last_seen_at=? WHERE id=?`, utc(at), id)
	if err != nil {
		return fmt.Errorf("更新 slave 最后上报时间失败: %w", err)
	}
	return nil
}

// UpdateSlaveAgentVersion 更新 slave 二进制版本。
func (s *Store) UpdateSlaveAgentVersion(id, version string) error {
	if _, err := s.db.Exec(`UPDATE slave SET agent_version=? WHERE id=?`, version, id); err != nil {
		return fmt.Errorf("更新 slave 版本失败: %w", err)
	}
	return nil
}

// DeleteSlave 删除 slave 行。
func (s *Store) DeleteSlave(id string) error {
	if _, err := s.db.Exec(`DELETE FROM slave WHERE id=?`, id); err != nil {
		return fmt.Errorf("删除 slave 失败: %w", err)
	}
	return nil
}

// EnsureBootstrapToken 返回当前引导码；不存在时生成一个并落库。
//
// 引导码明文存放在 setting 表（便于 UI 重新展示），哈希存放在 bootstrap_token 表。
func (s *Store) EnsureBootstrapToken() (string, error) {
	token, err := s.GetSetting(settingBootstrapToken)
	if err == nil && token != "" {
		revoked, _ := s.GetSetting(settingBootstrapRevoked)
		if revoked != "1" {
			return token, nil
		}
	}
	return s.RotateBootstrapToken()
}

// GetBootstrapToken 返回当前引导码明文。
func (s *Store) GetBootstrapToken() (string, error) {
	token, err := s.GetSetting(settingBootstrapToken)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", ErrNotFound
	}
	return token, nil
}

// RotateBootstrapToken 生成并保存新的引导码，同时吊销旧的。
func (s *Store) RotateBootstrapToken() (string, error) {
	token, err := crypt.NewToken()
	if err != nil {
		return "", fmt.Errorf("生成引导码失败: %w", err)
	}
	hash := crypt.HashToken(token)
	now := time.Now().UTC()
	if _, err := s.db.Exec(`DELETE FROM bootstrap_token WHERE id=1`); err != nil {
		return "", fmt.Errorf("重置引导码记录失败: %w", err)
	}
	if _, err := s.db.Exec(
		`INSERT INTO bootstrap_token (id, token_hash, created_at, revoked_at) VALUES (1,?,?,NULL)`,
		hash, now); err != nil {
		return "", fmt.Errorf("写入引导码失败: %w", err)
	}
	if err := s.SetSetting(settingBootstrapToken, token); err != nil {
		return "", err
	}
	if err := s.SetSetting(settingBootstrapRevoked, "0"); err != nil {
		return "", err
	}
	return token, nil
}

// RevokeBootstrapToken 吊销引导码。
func (s *Store) RevokeBootstrapToken() error {
	if _, err := s.db.Exec(
		`UPDATE bootstrap_token SET revoked_at=? WHERE id=1`, time.Now().UTC()); err != nil {
		return fmt.Errorf("吊销引导码失败: %w", err)
	}
	return s.SetSetting(settingBootstrapRevoked, "1")
}

// IsBootstrapRevoked 返回引导码是否已被吊销。
func (s *Store) IsBootstrapRevoked() bool {
	revoked, err := s.GetSetting(settingBootstrapRevoked)
	return err == nil && revoked == "1"
}

// BootstrapTokenHash 返回当前引导码的哈希（用于比对）。
func (s *Store) BootstrapTokenHash() (string, error) {
	var hash string
	err := s.db.QueryRow(`SELECT token_hash FROM bootstrap_token WHERE id=1`).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("读取引导码哈希失败: %w", err)
	}
	return hash, nil
}
