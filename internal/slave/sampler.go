package slave

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PanC123/LEAP/internal/filepool"
	"github.com/PanC123/LEAP/internal/limiter"
	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/metrics/proc"
	"github.com/PanC123/LEAP/internal/protocol"
)

// bitsPerByte 是字节与比特换系数（速率统一用 bit/s）。
const bitsPerByte = 8

// SampleResult 是一拍采集的结果。
type SampleResult struct {
	OS              metrics.OSMetrics
	Load            metrics.LoadMetrics
	Bandwidth       metrics.BandwidthMetrics
	Latency         *protocol.LatencyDelta
	RedirectLatency *protocol.LatencyDelta
	Local           protocol.LocalState
}

// Sampler 负责把 OS 指标、压测计数与 histogram 差量组装成一拍上报数据。
//
// 速率类字段一律由相邻两拍差分得到（架构文档 §8.4 比率口径）。
type Sampler struct {
	mu        sync.Mutex
	collector proc.Collector
	counters  *Counters
	tracker   *limiter.BandwidthTracker
	pool      atomic.Pointer[filepool.Pool]

	watermark float64
	bwLimit   uint64

	prevBytesUp   uint64
	prevBytesDown uint64
	prevAt        time.Time
	primed        bool
}

// NewSampler 创建采样器。
func NewSampler(collector proc.Collector, counters *Counters, tracker *limiter.BandwidthTracker) *Sampler {
	return &Sampler{
		collector: collector,
		counters:  counters,
		tracker:   tracker,
		watermark: limiter.DefaultDiskWatermark,
	}
}

// SetPool 绑定当前任务的文件池（任务切换时更新）。
func (s *Sampler) SetPool(pool *filepool.Pool) {
	s.pool.Store(pool)
}

// SetDiskWatermark 设置磁盘水位。
func (s *Sampler) SetDiskWatermark(w float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w > 0 && w <= 1 {
		s.watermark = w
	}
}

// SetBandwidthLimit 设置带宽上限（bit/s，0 = 不限）。
func (s *Sampler) SetBandwidthLimit(bps uint64) {
	s.mu.Lock()
	s.bwLimit = bps
	s.mu.Unlock()
	if s.tracker != nil {
		s.tracker.SetLimit(bps)
	}
}

// Sample 采集一拍数据。concurrency 是当前实际并发（带宽锁定点需要）。
func (s *Sampler) Sample(now time.Time, concurrency int) SampleResult {
	var res SampleResult

	osMetrics := metrics.OSMetrics{}
	if s.collector != nil {
		if sample, err := s.collector.Collect(); err == nil {
			osMetrics = metrics.OSMetrics{
				CPUPercent:    sample.CPUPercent,
				MemTotalBytes: sample.MemTotalBytes,
				MemUsedBytes:  sample.MemUsedBytes,
				DiskReadBps:   sample.DiskReadBps,
				DiskWriteBps:  sample.DiskWriteBps,
				NetRxBps:      sample.NetRxBps,
				NetTxBps:      sample.NetTxBps,

				CPUUserPercent:    sample.CPUUserPercent,
				CPUNicePercent:    sample.CPUNicePercent,
				CPUSystemPercent:  sample.CPUSystemPercent,
				CPUIowaitPercent:  sample.CPUIowaitPercent,
				CPUIdlePercent:    sample.CPUIdlePercent,
				CPUSoftIrqPercent: sample.CPUSoftIrqPercent,

				MemCacheBytes:     sample.MemCacheBytes,
				MemBufferBytes:    sample.MemBufferBytes,
				MemAnonBytes:      sample.MemAnonBytes,
				MemSlabBytes:      sample.MemSlabBytes,
				MemSharedBytes:    sample.MemSharedBytes,
				MemSwapTotalBytes: sample.MemSwapTotalBytes,
				MemSwapUsedBytes:  sample.MemSwapUsedBytes,

				DiskIOUtilPercent: sample.DiskIOUtilPercent,
				DiskIOMs:          sample.DiskIOMs,
				DiskAwaitMs:       sample.DiskAwaitMs,
				DiskReadOps:       sample.DiskReadOps,
				DiskWriteOps:      sample.DiskWriteOps,
				DiskReadIops:      sample.DiskReadIops,
				DiskWriteIops:     sample.DiskWriteIops,

				NetRxBpsByIface: sample.NetRxBpsByIface,
				NetTxBpsByIface: sample.NetTxBpsByIface,

				NetUtilPercent:        sample.NetUtilPercent,
				NetSpeedBps:           sample.NetSpeedBps,
				NetUtilPercentByIface: sample.NetUtilPercentByIface,
				NetSpeedBpsByIface:    sample.NetSpeedBpsByIface,
				Flows:                 convertFlows(sample.Flows),
			}
		}
	}
	res.OS = osMetrics

	load := s.counters.Load()
	res.Load = load

	s.mu.Lock()
	dt := now.Sub(s.prevAt).Seconds()
	// 上传/下载速率：由字节累计差分得到，再换算成 bit/s（`_bps` 的统一口径）。
	uploadBps, downloadBps := 0.0, 0.0
	if s.primed && dt > 0 {
		uploadBps = rateOf(load.BytesUploaded, s.prevBytesUp, dt) * bitsPerByte
		downloadBps = rateOf(load.BytesDownloaded, s.prevBytesDown, dt) * bitsPerByte
	}
	s.prevBytesUp = load.BytesUploaded
	s.prevBytesDown = load.BytesDownloaded
	s.prevAt = now
	s.primed = true
	watermark := s.watermark
	bwLimit := s.bwLimit
	s.mu.Unlock()

	// 网卡总流量（已是 bit/s，与限流阈值同量纲）喂给带宽跟踪器。
	nicBps := osMetrics.NetRxBps + osMetrics.NetTxBps
	if s.tracker != nil {
		s.tracker.Observe(nicBps, concurrency)
	}

	res.Bandwidth = metrics.BandwidthMetrics{
		UploadBps:   uploadBps,
		DownloadBps: downloadBps,
		NICRxBps:    osMetrics.NetRxBps,
		NICTxBps:    osMetrics.NetTxBps,
	}

	// 始终带上 latency 字段（无新增时为空差量），便于 master 侧稳定解析。
	delta, err := s.counters.LatencyDelta()
	if err != nil {
		slog.Warn("取出延迟差量失败", "err", err)
	}
	if delta == nil {
		delta = &protocol.LatencyDelta{}
	}
	res.Latency = delta

	// 重定向跳差量：无新增时为空差量（与主 latency 保持一致的解析稳定性）。
	rdelta, err := s.counters.RedirectLatencyDelta()
	if err != nil {
		slog.Warn("取出重定向延迟差量失败", "err", err)
	}
	if rdelta == nil {
		rdelta = &protocol.LatencyDelta{}
	}
	res.RedirectLatency = rdelta

	res.Local = s.localState(nicBps, watermark, bwLimit)
	return res
}

// localState 组装本地状态与约束快照。
func (s *Sampler) localState(nicBps float64, watermark float64, bwLimit uint64) protocol.LocalState {
	local := protocol.LocalState{
		DiskWatermark:     watermark,
		BandwidthLimitBps: bwLimit,
		NICBps:            nicBps,
	}
	pool := s.pool.Load()
	if pool == nil {
		return local
	}
	local.FilesReady = pool.ReadyCount()
	local.FilesPlanned = pool.TargetCount()
	local.FilesUploaded = pool.UploadedCount()
	local.PoolBytes = pool.PoolBytes()
	if total, used, err := pool.DiskUsage(); err == nil {
		local.DiskTotalBytes = total
		local.DiskUsedBytes = used
	}
	if s.tracker != nil {
		local.BandwidthLocked = s.tracker.IsLocked()
	}
	return local
}

// rateOf 计算两次累计值之间的速率（字节/s；调用方负责换算成 bit/s）。
func rateOf(cur, prev uint64, dt float64) float64 {
	if cur < prev || dt <= 0 {
		return 0
	}
	return float64(cur-prev) / dt
}

// convertFlows 把 proc.Flow 转换为 metrics.SocketFlow。
func convertFlows(in []proc.Flow) []metrics.SocketFlow {
	if len(in) == 0 {
		return nil
	}
	out := make([]metrics.SocketFlow, 0, len(in))
	for _, f := range in {
		out = append(out, metrics.SocketFlow{
			Direction: f.Direction, Source: f.Source, Destination: f.Destination,
			Bps: f.Bps, Bytes: f.Bytes,
		})
	}
	return out
}
