package limiter

import (
	"math"
	"testing"

	"github.com/PanC123/LEAP/internal/protocol"
)

// 单位换算常量：测试用例中的 G / MB 均按二进制单位计算。
const (
	gib = 1 << 30
	mib = 1 << 20
)

// TestDiskCapHeadroom 验证磁盘公式：总量 100G、已用 50G、水位 0.9、文件 10MB、就绪 100
// → canGenerate = (90G-50G)/10MB = 4096，diskCap = 4196。
func TestDiskCapHeadroom(t *testing.T) {
	in := DiskInput{
		TotalBytes: 100 * gib,
		UsedBytes:  50 * gib,
		Watermark:  0.9,
		FileSize:   10 * mib,
		FilesReady: 100,
	}
	cap, canGenerate := DiskCap(in)
	if canGenerate != 4096 {
		t.Errorf("canGenerate = %d, 期望 4096", canGenerate)
	}
	if cap != 4196 {
		t.Errorf("diskCap = %d, 期望 4196", cap)
	}
}

// TestDiskCapOverWatermark 验证已用超过水位时 canGenerate = 0 且 diskCap == filesReady。
func TestDiskCapOverWatermark(t *testing.T) {
	in := DiskInput{
		TotalBytes: 100 * gib,
		UsedBytes:  95 * gib,
		Watermark:  0.9,
		FileSize:   10 * mib,
		FilesReady: 100,
	}
	cap, canGenerate := DiskCap(in)
	if canGenerate != 0 {
		t.Errorf("canGenerate = %d, 期望 0", canGenerate)
	}
	if cap != 100 {
		t.Errorf("diskCap = %d, 期望等于 filesReady 100", cap)
	}
}

// TestDiskCapIsAdditive 验证「文件就绪数 + 可再生数」是加法关系（不是取小）。
func TestDiskCapIsAdditive(t *testing.T) {
	in := DiskInput{
		TotalBytes: 100 * gib,
		UsedBytes:  0,
		Watermark:  0.9,
		FileSize:   10 * mib,
		FilesReady: 7,
	}
	cap, canGenerate := DiskCap(in)
	if canGenerate != int(90*gib/(10*mib)) {
		t.Errorf("canGenerate = %d, 期望 %d", canGenerate, int(90*gib/(10*mib)))
	}
	if cap != 7+canGenerate {
		t.Errorf("diskCap = %d, 期望 %d（加法关系）", cap, 7+canGenerate)
	}
}

// TestDiskCapZeroFileSize 验证文件大小非法时不产生可再生文件。
func TestDiskCapZeroFileSize(t *testing.T) {
	in := DiskInput{TotalBytes: 100 * gib, UsedBytes: 0, Watermark: 0.9, FilesReady: 5}
	cap, canGenerate := DiskCap(in)
	if canGenerate != 0 {
		t.Errorf("canGenerate = %d, 期望 0", canGenerate)
	}
	if cap != 5 {
		t.Errorf("diskCap = %d, 期望 5", cap)
	}
}

// TestBandwidthLocksAt80Percent 验证连续 3 次观测 85% → locked=true，
// 且 LockedAtConc 等于锁定瞬间的并发。
func TestBandwidthLocksAt80Percent(t *testing.T) {
	const limit = 1000
	tr := NewBandwidthTracker(limit)
	for i := 0; i < 3; i++ {
		tr.Observe(float64(limit)*0.85, 42)
	}
	state := tr.State()
	if !state.Locked {
		t.Fatal("连续观测 85% 后应锁定")
	}
	if state.LockedAtConc != 42 {
		t.Errorf("LockedAtConc = %d, 期望 42", state.LockedAtConc)
	}
	if state.LimitBps != limit {
		t.Errorf("LimitBps = %d, 期望 %d", state.LimitBps, limit)
	}
}

// TestBandwidthUnlocksBelow70Percent 验证锁定后观测 65% → 解锁。
//
// 注意：移动平均窗口是 2 个样本，因此需要连续两次 65% 才能把均值拉下来。
func TestBandwidthUnlocksBelow70Percent(t *testing.T) {
	const limit = 1000
	tr := NewBandwidthTracker(limit)
	tr.Observe(float64(limit)*0.85, 10)
	tr.Observe(float64(limit)*0.85, 10)
	if !tr.IsLocked() {
		t.Fatal("应处于锁定状态")
	}
	tr.Observe(float64(limit)*0.65, 10)
	if !tr.IsLocked() {
		t.Error("单次 65% 采样后移动平均仍为 75%，应保持锁定")
	}
	tr.Observe(float64(limit)*0.65, 10)
	if tr.IsLocked() {
		t.Error("连续 65% 采样后移动平均降到 65%，应解锁")
	}
}

// TestBandwidthDeadZoneKeepsState 验证 65%~80% 死区内保持原状态。
func TestBandwidthDeadZoneKeepsState(t *testing.T) {
	const limit = 1000
	tr := NewBandwidthTracker(limit)
	tr.Observe(float64(limit)*0.85, 10)
	tr.Observe(float64(limit)*0.85, 10)
	if !tr.IsLocked() {
		t.Fatal("应处于锁定状态")
	}
	// 75% 处于死区：保持锁定。
	tr.Observe(float64(limit)*0.75, 10)
	tr.Observe(float64(limit)*0.75, 10)
	if !tr.IsLocked() {
		t.Error("死区内应保持锁定状态")
	}

	// 未锁定时进入死区：保持解锁。
	tr2 := NewBandwidthTracker(limit)
	tr2.Observe(float64(limit)*0.75, 10)
	tr2.Observe(float64(limit)*0.75, 10)
	if tr2.IsLocked() {
		t.Error("死区内应保持未锁定状态")
	}
}

// TestBandwidthUnlimitedNeverLocks 验证限流为 0（不限）时永不锁定。
func TestBandwidthUnlimitedNeverLocks(t *testing.T) {
	tr := NewBandwidthTracker(0)
	for i := 0; i < 5; i++ {
		tr.Observe(1e12, 100)
	}
	if tr.IsLocked() {
		t.Error("不限流时不应锁定")
	}
}

// TestBandwidthMovingAverage 验证 2 秒移动平均的计算。
func TestBandwidthMovingAverage(t *testing.T) {
	tr := NewBandwidthTracker(1000)
	tr.Observe(100, 1)
	state := tr.Observe(300, 1)
	if math.Abs(state.AvgBps-200) > 0.001 {
		t.Errorf("AvgBps = %f, 期望 200", state.AvgBps)
	}
	state = tr.Observe(500, 1)
	if math.Abs(state.AvgBps-400) > 0.001 {
		t.Errorf("AvgBps = %f, 期望 400（窗口只保留最近 2 个样本）", state.AvgBps)
	}
}

// TestComputeLocalCapPicksTightest 验证四项同时存在时取最小且原因正确。
func TestComputeLocalCapPicksTightest(t *testing.T) {
	in := LocalInput{
		Quota:           100,
		FilesReady:      50,
		DiskCap:         80,
		BandwidthCap:    40,
		BandwidthLocked: true,
	}
	got := ComputeLocalCap(in)
	if got.Cap != 40 {
		t.Errorf("Cap = %d, 期望 40", got.Cap)
	}
	if got.Reason != ReasonBandwidth {
		t.Errorf("Reason = %q, 期望 %q", got.Reason, ReasonBandwidth)
	}
}

// TestComputeLocalCapReasonPriority 验证并列时 files > disk > bandwidth 的优先级。
func TestComputeLocalCapReasonPriority(t *testing.T) {
	cases := []struct {
		name string
		in   LocalInput
		want string
	}{
		{
			name: "文件与磁盘并列取文件",
			in:   LocalInput{Quota: 100, FilesReady: 30, DiskCap: 30, BandwidthCap: math.MaxInt},
			want: ReasonFiles,
		},
		{
			name: "磁盘与带宽并列取磁盘",
			in:   LocalInput{Quota: 100, FilesReady: 90, DiskCap: 30, BandwidthCap: 30, BandwidthLocked: true},
			want: ReasonDisk,
		},
		{
			name: "配额最紧时无本地约束",
			in:   LocalInput{Quota: 10, FilesReady: 90, DiskCap: 90, BandwidthCap: math.MaxInt},
			want: ReasonNone,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ComputeLocalCap(c.in)
			if got.Reason != c.want {
				t.Errorf("Reason = %q, 期望 %q", got.Reason, c.want)
			}
		})
	}
}

// TestComputeLocalCapBandwidthUnlockedDoesNotConstrain 验证带宽未锁定时不影响上限。
func TestComputeLocalCapBandwidthUnlockedDoesNotConstrain(t *testing.T) {
	in := LocalInput{
		Quota:           100,
		FilesReady:      100,
		DiskCap:         100,
		BandwidthCap:    1,
		BandwidthLocked: false,
	}
	got := ComputeLocalCap(in)
	if got.Cap != 100 {
		t.Errorf("Cap = %d, 期望 100", got.Cap)
	}
	if got.Reason != ReasonNone {
		t.Errorf("Reason = %q, 期望 %q", got.Reason, ReasonNone)
	}
}

// TestLimiterReasonsMatchProtocol 验证 limiter 的原因字面量与 protocol.LimitReason 一致。
func TestLimiterReasonsMatchProtocol(t *testing.T) {
	if ReasonNone != string(protocol.LimitNone) {
		t.Errorf("ReasonNone = %q, 期望 %q", ReasonNone, protocol.LimitNone)
	}
	if ReasonFiles != string(protocol.LimitFiles) {
		t.Errorf("ReasonFiles = %q, 期望 %q", ReasonFiles, protocol.LimitFiles)
	}
	if ReasonDisk != string(protocol.LimitDisk) {
		t.Errorf("ReasonDisk = %q, 期望 %q", ReasonDisk, protocol.LimitDisk)
	}
	if ReasonBandwidth != string(protocol.LimitBandwidth) {
		t.Errorf("ReasonBandwidth = %q, 期望 %q", ReasonBandwidth, protocol.LimitBandwidth)
	}
}
