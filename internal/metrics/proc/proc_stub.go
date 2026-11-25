//go:build !linux

package proc

// stubCollector 是非 Linux 平台的空实现。
type stubCollector struct{}

// Collect 返回零值样本与 ErrUnsupported。
func (stubCollector) Collect() (Sample, error) {
	return Sample{}, ErrUnsupported
}

// NewCollector 创建当前平台的采集器（非 Linux 平台返回空实现）。
func NewCollector() (Collector, error) {
	return stubCollector{}, nil
}

// NewCollectorWithDisk 创建只统计指定磁盘的采集器（非 Linux 平台返回空实现）。
func NewCollectorWithDisk(device string) (Collector, error) {
	return stubCollector{}, nil
}

// NewCollectorWithDevices 创建可指定磁盘/网卡的采集器（非 Linux 平台返回空实现）。
func NewCollectorWithDevices(disk, nic string) (Collector, error) {
	return stubCollector{}, nil
}
