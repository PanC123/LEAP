//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package filepool

import (
	"fmt"
	"syscall"
)

// diskUsage 通过 statfs 返回 path 所在文件系统的总量与已用量。
func diskUsage(path string) (totalBytes uint64, usedBytes uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %s 失败: %w", path, err)
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	avail := st.Bavail * bsize
	if total < avail {
		return total, 0, nil
	}
	return total, total - avail, nil
}
