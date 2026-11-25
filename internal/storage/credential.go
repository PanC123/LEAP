package storage

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/PanC123/LEAP/internal/crypt"
)

// setting 表中信封加密与管理密码相关的键。
const (
	settingKEKSalt      = "kek_salt"
	settingDeviceKey    = "device_key"
	settingPasswordHash = "admin_password_hash"
	settingPasswordSalt = "admin_password_salt"
)

const (
	// kekInfo 是 KEK 派生的上下文串。
	kekInfo = "afb-kek-v1"
	// passwordInfo 是管理密码哈希派生的上下文串。
	passwordInfo = "afb-password-v1"
	// passwordIterations 是 PBKDF2 迭代次数。
	passwordIterations = 100000
)

// CredentialRow 是凭据表的一行。
type CredentialRow struct {
	ID          string
	Name        string
	Kind        string
	Username    string
	SecretCT    []byte
	SecretNonce []byte
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// UpsertCredential 写入或更新凭据。
func (s *Store) UpsertCredential(row CredentialRow) error {
	_, err := s.db.Exec(`
		INSERT INTO credential (id, name, kind, username, secret_ct, secret_nonce, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, kind=excluded.kind, username=excluded.username,
			secret_ct=excluded.secret_ct, secret_nonce=excluded.secret_nonce,
			updated_at=excluded.updated_at`,
		row.ID, row.Name, row.Kind, row.Username, row.SecretCT, row.SecretNonce,
		utc(row.CreatedAt), utc(row.UpdatedAt))
	if err != nil {
		return fmt.Errorf("写入凭据失败: %w", err)
	}
	return nil
}

// GetCredential 按 ID 读取凭据。
func (s *Store) GetCredential(id string) (CredentialRow, error) {
	row := CredentialRow{}
	err := s.db.QueryRow(`
		SELECT id, name, kind, username, secret_ct, secret_nonce, created_at, updated_at
		FROM credential WHERE id = ?`, id).
		Scan(&row.ID, &row.Name, &row.Kind, &row.Username, &row.SecretCT, &row.SecretNonce,
			&row.CreatedAt, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return CredentialRow{}, fmt.Errorf("%w: credential %s", ErrNotFound, id)
	}
	if err != nil {
		return CredentialRow{}, fmt.Errorf("读取凭据失败: %w", err)
	}
	row.CreatedAt = row.CreatedAt.UTC()
	row.UpdatedAt = row.UpdatedAt.UTC()
	return row, nil
}

// ListCredentials 返回全部凭据（按创建时间升序）。
func (s *Store) ListCredentials() ([]CredentialRow, error) {
	rows, err := s.db.Query(`
		SELECT id, name, kind, username, secret_ct, secret_nonce, created_at, updated_at
		FROM credential ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("查询凭据列表失败: %w", err)
	}
	defer rows.Close()

	var out []CredentialRow
	for rows.Next() {
		var row CredentialRow
		if err := rows.Scan(&row.ID, &row.Name, &row.Kind, &row.Username, &row.SecretCT,
			&row.SecretNonce, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, fmt.Errorf("扫描凭据行失败: %w", err)
		}
		row.CreatedAt = row.CreatedAt.UTC()
		row.UpdatedAt = row.UpdatedAt.UTC()
		out = append(out, row)
	}
	return out, rows.Err()
}

// DeleteCredential 删除凭据。
func (s *Store) DeleteCredential(id string) error {
	if _, err := s.db.Exec(`DELETE FROM credential WHERE id=?`, id); err != nil {
		return fmt.Errorf("删除凭据失败: %w", err)
	}
	return nil
}

// Keyring 管理信封加密的 DEK（数据加密密钥）。
//
// KEK = PBKDF2(管理密码, kek_salt, 100000, "afb-kek-v1")
// DEK = 32 字节随机，用 KEK 加密后存放在 keyring 表
// 凭据密文 = AES-256-GCM(DEK, secret)
type Keyring struct {
	store *Store
	dek   []byte
}

// NewKeyring 初始化或加载 DEK。
//
// KEK 派生自「设备密钥」（随机 32 字节，保存在 DB 中，依赖数据目录的文件权限保护），
// 而不是管理密码：admin 口令在 DB 中只保存 PBKDF2 哈希，master 重启后无法还原明文，
// 若用口令派生 KEK，重启将导致全部凭据无法解密。
func NewKeyring(store *Store) (*Keyring, error) {
	salt, err := store.GetOrCreateRandom(settingKEKSalt, 16)
	if err != nil {
		return nil, err
	}
	deviceKey, err := store.GetOrCreateRandom(settingDeviceKey, crypt.KeyLen)
	if err != nil {
		return nil, err
	}
	kek := crypt.DeriveKey(deviceKey, salt, passwordIterations, kekInfo)

	var dekNonce, dekCT []byte
	var createdAt time.Time
	err = store.DB().QueryRow(`SELECT dek_nonce, dek_ct, created_at FROM keyring WHERE id=1`).
		Scan(&dekNonce, &dekCT, &createdAt)
	switch {
	case err == nil:
		dek, err := crypt.Open(kek, dekCT, dekNonce)
		if err != nil {
			return nil, fmt.Errorf("解出数据加密密钥失败（管理密码可能已变更）: %w", err)
		}
		return &Keyring{store: store, dek: dek}, nil
	case errors.Is(err, sql.ErrNoRows):
		dekBytes, err := crypt.RandomBytes(crypt.KeyLen)
		if err != nil {
			return nil, fmt.Errorf("生成数据加密密钥失败: %w", err)
		}
		ct, nonce, err := crypt.Seal(kek, dekBytes)
		if err != nil {
			return nil, fmt.Errorf("加密数据加密密钥失败: %w", err)
		}
		if _, err := store.DB().Exec(
			`INSERT INTO keyring (id, dek_nonce, dek_ct, created_at) VALUES (1,?,?,?)`,
			nonce, ct, time.Now().UTC()); err != nil {
			return nil, fmt.Errorf("写入数据加密密钥失败: %w", err)
		}
		return &Keyring{store: store, dek: dekBytes}, nil
	default:
		return nil, fmt.Errorf("读取数据加密密钥失败: %w", err)
	}
}

// Encrypt 用 DEK 加密明文。
func (k *Keyring) Encrypt(plain []byte) (ciphertext, nonce []byte, err error) {
	return crypt.Seal(k.dek, plain)
}

// Decrypt 用 DEK 解密密文。
func (k *Keyring) Decrypt(ciphertext, nonce []byte) ([]byte, error) {
	return crypt.Open(k.dek, ciphertext, nonce)
}

// SetPassword 设置或更新管理密码（PBKDF2-HMAC-SHA256 哈希落库，不存明文）。
func (s *Store) SetPassword(password string) error {
	salt, err := s.GetOrCreateRandom(settingPasswordSalt, 16)
	if err != nil {
		return err
	}
	hash := crypt.DeriveKey([]byte(password), salt, passwordIterations, passwordInfo)
	return s.SetSetting(settingPasswordHash, hex.EncodeToString(hash))
}

// VerifyPassword 校验管理密码。
func (s *Store) VerifyPassword(password string) bool {
	stored, err := s.GetSetting(settingPasswordHash)
	if err != nil || stored == "" {
		return false
	}
	salt, err := s.GetOrCreateRandom(settingPasswordSalt, 16)
	if err != nil {
		return false
	}
	want := crypt.DeriveKey([]byte(password), salt, passwordIterations, passwordInfo)
	return crypt.EqualConstantTime(hex.EncodeToString(want), stored)
}

// HasPassword 返回是否已设置管理密码。
func (s *Store) HasPassword() bool {
	stored, err := s.GetSetting(settingPasswordHash)
	return err == nil && stored != ""
}

// maskSecret 返回凭据的掩码展示（绝不返回明文或密文）。
func maskSecret(kind, username, secret string) string {
	switch kind {
	case "basic":
		return username + ":••••••"
	case "apikey", "token":
		if len(secret) >= 4 {
			return "••••••（末 4 位 " + secret[len(secret)-4:] + "）"
		}
		return "••••••"
	default:
		return "••••••"
	}
}

// CredentialView 是凭据的对外展示形态（只含掩码）。
type CredentialView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Username string `json:"username"`
	Masked   string `json:"masked"`
}

// View 返回凭据的展示视图。
func (c CredentialRow) View(plain string) CredentialView {
	return CredentialView{
		ID:       c.ID,
		Name:     c.Name,
		Kind:     c.Kind,
		Username: c.Username,
		Masked:   maskSecret(c.Kind, c.Username, plain),
	}
}

// jsonString 序列化 map 为 JSON 字符串（用于状态码分布列）。
func jsonString(v map[string]uint64) string {
	if len(v) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// parseJSONUint64Map 解析状态码分布 JSON。
func parseJSONUint64Map(raw string) map[string]uint64 {
	out := map[string]uint64{}
	if raw == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]uint64{}
	}
	return out
}
