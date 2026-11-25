package slave

import (
	"strconv"
	"sync"
	"time"

	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/scenario"
)

// StatusKeyError 是传输层错误（无 HTTP 状态码）的状态码键。
const StatusKeyError = "err"

// Counters 维护尝试级与完成级计数器与字节累加器（并发安全）。
//
// 两层指标互不干扰（共识 §7.3.1）：
//   - 尝试级：每一次 HTTP 尝试都计数，并写入 histogram；
//   - 完成级：一个逻辑操作最终成功（或被中止）才计数。
type Counters struct {
	mu            sync.Mutex
	load          metrics.LoadMetrics
	statusCodes   map[string]uint64
	hist          *metrics.Histogram // 每次 HTTP 尝试（主口径：整链端到端耗时）
	redirectHist  *metrics.Histogram // 每次重定向跳（独立桶：仅 3xx 有 Location 的跳）
	redirectCount uint64             // 重定向跳总数

	// destinations 是本任务累计的按目标 host 流量；requests 是可选明细增量。
	destinations   map[string]*protocol.DestinationStat
	requests       []protocol.RequestRecord
	recordRequests bool
}

// NewCounters 创建计数器。
func NewCounters() *Counters {
	return &Counters{
		statusCodes:  map[string]uint64{},
		hist:         metrics.NewHistogram(),
		redirectHist: metrics.NewHistogram(),
		destinations: map[string]*protocol.DestinationStat{},
	}
}

// Reset 清空计数与延迟直方图。
//
// 用于「任务开始时重置」：压测任务的指标必须是**该任务内**的量，
// 否则第 N 个任务的报告里会含前 N-1 个任务的累计值（跨任务污染）。
func (c *Counters) Reset() {
	c.mu.Lock()
	c.load = metrics.LoadMetrics{}
	c.statusCodes = map[string]uint64{}
	c.destinations = map[string]*protocol.DestinationStat{}
	c.requests = nil
	c.mu.Unlock()
	c.hist.Reset()
	c.redirectHist.Reset()
	c.redirectCount = 0
}

// RecordAttempt 记录一次 HTTP 尝试。
//
// 每次尝试（含失败）都会写入 histogram，这是「尝试失败率可观测」的前提。
func (c *Counters) RecordAttempt(dir scenario.Direction, dur time.Duration, status int, err error) {
	c.mu.Lock()
	c.load.AttemptsTotal++
	switch dir {
	case scenario.DirectionUpload:
		c.load.UploadAttempts++
	case scenario.DirectionDownload:
		c.load.DownloadAttempts++
	}
	if err != nil {
		c.load.AttemptsFailed++
		c.statusCodes[StatusKeyError]++
	} else if status >= 400 {
		c.load.AttemptsFailed++
		c.statusCodes[strconv.Itoa(status)]++
	} else {
		c.statusCodes[strconv.Itoa(status)]++
	}
	c.mu.Unlock()

	if micros := dur.Microseconds(); micros > 0 {
		c.hist.Record(micros)
	}
}

// SetRecordRequests 设置是否记录请求明细（每个任务开始时由 master 指令下发）。
func (c *Counters) SetRecordRequests(enabled bool) {
	c.mu.Lock()
	c.recordRequests = enabled
	c.mu.Unlock()
}

// RecordDestination 记录一次请求的目标 host 流量（任务内累计）。
//
// 上传只计 Tx，下载只计 Rx；失败请求也计数，方便看目标失败率。
func (c *Counters) RecordDestination(host, ip, direction string, nbytes int64, failed bool) {
	if host == "" {
		host = "unknown"
	}
	if nbytes < 0 {
		nbytes = 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.destinations[host]
	if !ok {
		item = &protocol.DestinationStat{Host: host}
		c.destinations[host] = item
	}
	if ip != "" {
		item.IP = ip
	}
	item.Requests++
	if failed {
		item.Failed++
	}
	switch direction {
	case string(scenario.DirectionUpload):
		item.TxBytes += uint64(nbytes)
	case string(scenario.DirectionDownload):
		item.RxBytes += uint64(nbytes)
	}
}

// Destinations 返回按目标 host 的累计流量快照。
func (c *Counters) Destinations() []protocol.DestinationStat {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]protocol.DestinationStat, 0, len(c.destinations))
	for _, item := range c.destinations {
		out = append(out, *item)
	}
	return out
}

// RecordRequest 记录一条请求明细；未开启时是空操作。
//
// 单次上报最多保留 50000 条，避免极端高 RPS 且 master 暂时不可达时无限占用内存。
func (c *Counters) RecordRequest(rec protocol.RequestRecord) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.recordRequests || len(c.requests) >= 50000 {
		return
	}
	c.requests = append(c.requests, rec)
}

// Requests 返回当前待上报的请求明细副本。
func (c *Counters) Requests() []protocol.RequestRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]protocol.RequestRecord, len(c.requests))
	copy(out, c.requests)
	return out
}

// ClearRequests 清空已成功上报的请求明细。
func (c *Counters) ClearRequests() {
	c.mu.Lock()
	c.requests = nil
	c.mu.Unlock()
}

// RestoreRequests 把上报失败的一批明细放回缓冲区（避免网络抖动丢明细）。
func (c *Counters) RestoreRequests(records []protocol.RequestRecord) {
	if len(records) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// 优先保留新记录；总量仍受 50000 上限约束。
	room := 50000 - len(c.requests)
	if room <= 0 {
		return
	}
	if len(records) > room {
		records = records[len(records)-room:]
	}
	c.requests = append(records, c.requests...)
}

// RecordRedirect 记录一次重定向跳（独立桶，不影响 attempts_total 与主 histogram）。
//
// 状态码也单独计数到 status_codes["302"] 等，便于观测重定向比例；
// attempts_total 仍按「一次逻辑操作一次」统计，避免破坏现有失败率口径。
func (c *Counters) RecordRedirect(dur time.Duration, status int) {
	c.mu.Lock()
	c.redirectCount++
	c.statusCodes[strconv.Itoa(status)]++
	c.mu.Unlock()
	if micros := dur.Microseconds(); micros > 0 {
		c.redirectHist.Record(micros)
	}
}

// RedirectLatencyDelta 取出重定向 histogram 差量。
func (c *Counters) RedirectLatencyDelta() (*protocol.LatencyDelta, error) {
	encoded, count, err := c.redirectHist.Delta()
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, nil
	}
	return &protocol.LatencyDelta{B64: encoded, Count: count}, nil
}

// RecordCompleted 记录一个逻辑操作的成功完成，并累加字节数。
//
// 字节数只由成功请求累加。
func (c *Counters) RecordCompleted(dir scenario.Direction, nbytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load.CompletedOK++
	switch dir {
	case scenario.DirectionUpload:
		c.load.UploadCompletedOK++
		c.load.BytesUploaded += uint64(max64(nbytes, 0))
	case scenario.DirectionDownload:
		c.load.DownloadCompletedOK++
		c.load.BytesDownloaded += uint64(max64(nbytes, 0))
	}
}

// RecordAborted 记录一个被中止的逻辑操作（停止时仍在重试）。
func (c *Counters) RecordAborted(dir scenario.Direction) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load.CompletedAborted++
}

// SetConcurrency 更新当前实际并发与目标并发。
func (c *Counters) SetConcurrency(actual, target int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load.ConcurrencyActual = actual
	c.load.ConcurrencyTarget = target
}

// Load 返回当前累计指标快照。
func (c *Counters) Load() metrics.LoadMetrics {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.load
	out.StatusCodes = make(map[string]uint64, len(c.statusCodes))
	for k, v := range c.statusCodes {
		out.StatusCodes[k] = v
	}
	return out
}

// LatencyDelta 取出 histogram 差量（编码 + 计数）。
func (c *Counters) LatencyDelta() (*protocol.LatencyDelta, error) {
	encoded, count, err := c.hist.Delta()
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, nil
	}
	return &protocol.LatencyDelta{B64: encoded, Count: count}, nil
}

// Histogram 暴露 histogram（用于测试与诊断）。
func (c *Counters) Histogram() *metrics.Histogram {
	return c.hist
}

// max64 返回两数中的较大者。
func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
