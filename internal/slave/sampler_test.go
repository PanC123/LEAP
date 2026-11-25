package slave

import (
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/limiter"
	"github.com/PanC123/LEAP/internal/metrics/proc"
	"github.com/PanC123/LEAP/internal/scenario"
)

// fakeCollector 返回固定样本的 /proc 采集器（用于量纲断言）。
type fakeCollector struct {
	sample proc.Sample
}

// Collect 返回固定样本。
func (f fakeCollector) Collect() (proc.Sample, error) { return f.sample, nil }

// TestSamplerBandwidthIsBitPerSecond 验证：上传/下载速率的量纲是 bit/s
// （1024 字节/s → 8192 bit/s）。
func TestSamplerBandwidthIsBitPerSecond(t *testing.T) {
	counters := NewCounters()
	tracker := limiter.NewBandwidthTracker(0)
	sampler := NewSampler(fakeCollector{}, counters, tracker)

	// 第一拍取基线，随后在 1 秒内产生 1024/2048 字节的增量。
	base := time.Now()
	sampler.Sample(base, 0)
	counters.RecordCompleted(scenario.DirectionUpload, 1024)
	counters.RecordCompleted(scenario.DirectionDownload, 2048)
	res := sampler.Sample(base.Add(time.Second), 0)

	if res.Bandwidth.UploadBps != 8192 {
		t.Errorf("上传速率 = %f bit/s, 期望 8192（1024 字节/s × 8）", res.Bandwidth.UploadBps)
	}
	if res.Bandwidth.DownloadBps != 16384 {
		t.Errorf("下载速率 = %f bit/s, 期望 16384（2048 字节/s × 8）", res.Bandwidth.DownloadBps)
	}
}

// TestSamplerNicRateIsBitPerSecond 验证：上报的网卡速率是 bit/s。
func TestSamplerNicRateIsBitPerSecond(t *testing.T) {
	counters := NewCounters()
	tracker := limiter.NewBandwidthTracker(0)
	sampler := NewSampler(fakeCollector{sample: proc.Sample{NetRxBps: 3000, NetTxBps: 5000}}, counters, tracker)

	res := sampler.Sample(time.Now(), 0)
	if res.OS.NetRxBps != 3000 || res.OS.NetTxBps != 5000 {
		t.Errorf("OS 网卡速率 = %f/%f, 期望 3000/5000 bit/s", res.OS.NetRxBps, res.OS.NetTxBps)
	}
	if res.Local.NICBps != 8000 {
		t.Errorf("本地网卡总流量 = %f bit/s, 期望 8000", res.Local.NICBps)
	}
}

// TestSamplerBandwidthLimitSameUnit 验证：**限流阈值与网卡速率在同一量纲比较**
// （这是单位统一的核心风险点：若采样侧多乘或少乘 8，限流会误触发或永不触发）。
func TestSamplerBandwidthLimitSameUnit(t *testing.T) {
	const limitBps = 8000 // bit/s（即 1000 字节/s）

	// ① 网卡 800 bit/s（= 100 字节/s）→ 占阈值 10% → 不应锁定。
	tracker := limiter.NewBandwidthTracker(limitBps)
	counters := NewCounters()
	sampler := NewSampler(fakeCollector{sample: proc.Sample{NetRxBps: 800}}, counters, tracker)
	base := time.Now()
	sampler.Sample(base, 0)
	sampler.Sample(base.Add(time.Second), 0)
	if tracker.IsLocked() {
		t.Error("网卡 800 bit/s 仅为阈值 8000 bit/s 的 10%，不应锁定（量纲错乱会导致误限流）")
	}

	// ② 网卡 8000 bit/s → 达到阈值 → 应锁定。
	tracker2 := limiter.NewBandwidthTracker(limitBps)
	counters2 := NewCounters()
	sampler2 := NewSampler(fakeCollector{sample: proc.Sample{NetRxBps: 8000}}, counters2, tracker2)
	sampler2.Sample(base, 0)
	sampler2.Sample(base.Add(time.Second), 0)
	if !tracker2.IsLocked() {
		t.Error("网卡 8000 bit/s 达到阈值，应锁定（量纲错乱会导致限流失效）")
	}
}
