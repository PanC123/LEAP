package slave

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	// LocalStateFileName 是本地状态文件名。
	LocalStateFileName = "slave.json"
	// LocalStateFileMode 是本地状态文件权限（仅本机可读）。
	LocalStateFileMode os.FileMode = 0o600
	// LocalStateDirMode 是本地状态目录权限。
	LocalStateDirMode os.FileMode = 0o700
)

// 错误哨兵。
var (
	// ErrNoLocalState 表示本地尚无状态文件（首次接入）。
	ErrNoLocalState = errors.New("本地尚无 slave 状态文件")
)

// LocalState 是 slave 的本地持久状态（保存在 <data-dir>/slave.json）。
type LocalState struct {
	SlaveID string `json:"slave_id"`
	Token   string `json:"token"` // 专属 token（明文落盘，仅本机可读，文件权限 0600）
	// Bootstrap 是首次接入时使用的引导码：slave 重启后若专属 token 失效
	// （master 重建/清库），用它重新注册（会分配新的 slave_id）。
	Bootstrap string `json:"bootstrap_token,omitempty"`
	MasterURL string `json:"master_url"`
	Role      string `json:"role"`
	Version   int    `json:"version"`
}

// LocalStatePath 返回 <data-dir>/slave.json 的路径。
func LocalStatePath(dataDir string) string {
	return filepath.Join(dataDir, LocalStateFileName)
}

// LoadLocalState 读取本地状态文件；文件不存在时返回 ErrNoLocalState。
func LoadLocalState(path string) (LocalState, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LocalState{}, ErrNoLocalState
		}
		return LocalState{}, fmt.Errorf("读取 slave 状态文件失败: %w", err)
	}
	var st LocalState
	if err := json.Unmarshal(raw, &st); err != nil {
		return LocalState{}, fmt.Errorf("解析 slave 状态文件失败: %w", err)
	}
	return st, nil
}

// SaveLocalState 以 0600 权限原子写入本地状态文件。
func SaveLocalState(path string, st LocalState) error {
	if err := os.MkdirAll(filepath.Dir(path), LocalStateDirMode); err != nil {
		return fmt.Errorf("创建数据目录失败: %w", err)
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 slave 状态失败: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, LocalStateFileMode); err != nil {
		return fmt.Errorf("写 slave 状态文件失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("替换 slave 状态文件失败: %w", err)
	}
	// 兜底：确保权限为 0600（受 umask 影响时可能更宽）。
	if err := os.Chmod(path, LocalStateFileMode); err != nil {
		return fmt.Errorf("设置 slave 状态文件权限失败: %w", err)
	}
	return nil
}
