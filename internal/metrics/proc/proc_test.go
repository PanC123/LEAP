package proc

import (
	"runtime"
	"testing"
)

// TestCollectOnLinux 在 Linux 上跑一次真实采集，断言关键字段的合理性。
func TestCollectOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skipf("仅在 Linux 上执行真实采集，当前平台：%s", runtime.GOOS)
	}
	c, err := NewCollector()
	if err != nil {
		t.Fatalf("NewCollector 失败: %v", err)
	}
	first, err := c.Collect()
	if err != nil {
		t.Fatalf("Collect 失败: %v", err)
	}
	if first.MemTotalBytes == 0 {
		t.Error("MemTotalBytes 应大于 0")
	}
	if first.CPUPercent < 0 || first.CPUPercent > 100 {
		t.Errorf("CPUPercent = %f, 应在 [0,100]", first.CPUPercent)
	}
	if first.NetRxBps < 0 || first.NetTxBps < 0 {
		t.Errorf("网卡速率不应为负: rx=%f tx=%f", first.NetRxBps, first.NetTxBps)
	}
	if first.DiskReadBps < 0 || first.DiskWriteBps < 0 {
		t.Errorf("磁盘速率不应为负: read=%f write=%f", first.DiskReadBps, first.DiskWriteBps)
	}

	// 第二次采集会产生速率差分，数值仍应合理。
	second, err := c.Collect()
	if err != nil {
		t.Fatalf("第二次 Collect 失败: %v", err)
	}
	if second.CPUPercent < 0 || second.CPUPercent > 100 {
		t.Errorf("第二次 CPUPercent = %f, 应在 [0,100]", second.CPUPercent)
	}
	if second.NetRxBps < 0 {
		t.Errorf("第二次 NetRxBps = %f, 不应为负", second.NetRxBps)
	}
}

// TestStubOnNonLinux 验证非 Linux 平台返回 ErrUnsupported 与零值样本。
func TestStubOnNonLinux(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("Linux 平台有真实实现")
	}
	c, err := NewCollector()
	if err != nil {
		t.Fatalf("NewCollector 失败: %v", err)
	}
	s, err := c.Collect()
	if err == nil {
		t.Fatal("非 Linux 平台应返回 ErrUnsupported")
	}
	// Sample 含 map 字段，不能整体比较，逐字段判断是否为零值。
	if s.CPUPercent != 0 || s.MemTotalBytes != 0 || s.MemUsedBytes != 0 ||
		s.DiskReadBps != 0 || s.DiskWriteBps != 0 || s.NetRxBps != 0 || s.NetTxBps != 0 {
		t.Errorf("非 Linux 平台应返回零值样本，实际 %+v", s)
	}
}

// TestNetAndDiskRatesAreBitPerSecond 验证：网卡与磁盘速率的量纲是 bit/s
// （1000 字节/s → 8000 bit/s），与 `_bps` 后缀一致。
func TestNetAndDiskRatesAreBitPerSecond(t *testing.T) {
	net := netCounters{rxBytes: 1000, txBytes: 2000}
	disk := diskCounters{readBytes: 3000, writeBytes: 4000}

	if got := net.rxBps(netCounters{}, 1.0); got != 8000 {
		t.Errorf("rxBps = %f bit/s, 期望 8000（1000 字节/s × 8）", got)
	}
	if got := net.txBps(netCounters{}, 1.0); got != 16000 {
		t.Errorf("txBps = %f bit/s, 期望 16000", got)
	}
	if got := disk.readBps(diskCounters{}, 1.0); got != 24000 {
		t.Errorf("readBps = %f bit/s, 期望 24000", got)
	}
	if got := disk.writeBps(diskCounters{}, 1.0); got != 32000 {
		t.Errorf("writeBps = %f bit/s, 期望 32000", got)
	}
}

// TestRateOfIsBytesPerSecond 验证：底层计数差分仍是字节/s，换算只发生在出口。
func TestRateOfIsBytesPerSecond(t *testing.T) {
	if got := rateOf(1000, 0, 1.0); got != 1000 {
		t.Errorf("rateOf = %f, 期望 1000 字节/s", got)
	}
	if got := bytesToBits(rateOf(1000, 0, 1.0)); got != 8000 {
		t.Errorf("bytesToBits(rateOf) = %f, 期望 8000 bit/s", got)
	}
}

// TestNetUtilPercent 验证利用率口径：双向速率 / 链路速率，未知速率返回 0。
func TestNetUtilPercent(t *testing.T) {
	cases := []struct {
		rate  float64
		speed uint64
		want  float64
	}{
		{0, 10_000_000_000, 0},
		{5_000_000_000, 10_000_000_000, 50},
		{10_000_000_000, 10_000_000_000, 100},
		{20_000_000_000, 10_000_000_000, 100}, // 上限 100
		{5_000_000_000, 0, 0},                 // 速率未知
	}
	for _, c := range cases {
		if got := netUtilPercent(c.rate, c.speed); got != c.want {
			t.Errorf("netUtilPercent(%v, %d) = %v, 期望 %v", c.rate, c.speed, got, c.want)
		}
	}
}
