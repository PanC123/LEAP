//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package filepool

import "errors"

// ErrDiskUsageUnsupported 表示当前平台不支持 statfs。
var ErrDiskUsageUnsupported = errors.New("当前平台不支持 statfs 磁盘用量采集")

// diskUsage 在不支持 statfs 的平台上返回错误。
func diskUsage(path string) (totalBytes uint64, usedBytes uint64, err error) {
	return 0, 0, ErrDiskUsageUnsupported
}
