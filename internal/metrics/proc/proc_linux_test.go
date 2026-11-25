//go:build linux

package proc

import "testing"

// TestPartitionNamePattern 验证分区名兜底规则不会误伤整盘设备。
//
// 关键回归：nvme0n1 / mmcblk0 这类**整盘**以数字结尾，旧实现按
// 「最后一位是数字 → 分区」判断，会把它们整体跳过，导致磁盘指标恒为 0。
func TestPartitionNamePattern(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		// 整盘
		{"sda", false},
		{"vda", false},
		{"xvda", false},
		{"nvme0n1", false},
		{"nvme1n1", false},
		{"mmcblk0", false},
		// 分区
		{"sda1", true},
		{"sda12", true},
		{"vda1", true},
		{"xvda1", true},
		{"nvme0n1p1", true},
		{"nvme1n1p12", true},
		{"mmcblk0p1", true},
		{"md0p1", true},
	}
	for _, c := range cases {
		if got := partitionNamePattern.MatchString(c.name); got != c.want {
			t.Errorf("partitionNamePattern(%q) = %v, 期望 %v", c.name, got, c.want)
		}
	}
}

// TestCollectorStripsDevPrefix 验证 --disk /dev/sda 与 --disk sda 等价。
func TestCollectorStripsDevPrefix(t *testing.T) {
	c, err := NewCollectorWithDisk("/dev/sda")
	if err != nil {
		t.Fatalf("NewCollectorWithDisk 失败: %v", err)
	}
	linux, ok := c.(*LinuxCollector)
	if !ok {
		t.Fatalf("采集器类型 = %T, 期望 *LinuxCollector", c)
	}
	if linux.disk != "sda" {
		t.Errorf("disk = %q, 期望 sda（应去掉 /dev/ 前缀）", linux.disk)
	}
}

// TestNewCollectorRejectsUnknownNIC 验证：--nic 写错时启动阶段直接报错，
// 而不是静默采集到全 0。
func TestNewCollectorRejectsUnknownNIC(t *testing.T) {
	if _, err := NewCollectorWithDevices("", "definitely-not-a-real-nic"); err == nil {
		t.Fatal("未知网卡应返回错误")
	}
}
