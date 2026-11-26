package master

import (
	"sort"
	"sync"
	"time"

	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/protocol"
)

// ringCapacity 是每个 (taskID, slaveID) 的环形缓冲点数（1 小时 @1s）。
const ringCapacity = 3600

// SamplePoint 是一条时序采样点（SSE 与历史回放的数据结构）。
type SamplePoint struct {
	TS time.Time `json:"ts"`
	// SlaveID 是上报该采样点的节点 ID。
	//
	// 必须落库：monitor 角色的节点也会上报采样点（其压测侧字段恒为 0），
	// 若不区分来源，monitor 的零值点会与 worker 的压测点交错落在同一条时间轴上，
	// 前端画出的并发曲线会呈 0/N 剧烈交替的锯齿状。
	SlaveID        string `json:"slave_id"`
	Target         int    `json:"target"`
	Actual         int    `json:"actual"`
	AttemptsTotal  uint64 `json:"attempts_total"`
	AttemptsFailed uint64 `json:"attempts_failed"`
	CompletedOK    uint64 `json:"completed_ok"`
	// 本拍增量（落库口径，架构 §7 DDL：sample 表记增量）。
	// 累计值在上面的 attempts_total/attempts_failed/completed_ok（实时展示用）。
	AttemptsTotalDelta  uint64  `json:"attempts_total_delta"`
	AttemptsFailedDelta uint64  `json:"attempts_failed_delta"`
	CompletedOKDelta    uint64  `json:"completed_ok_delta"`
	UploadBps           float64 `json:"upload_bps"`
	DownloadBps         float64 `json:"download_bps"`
	CPUPercent          float64 `json:"cpu_percent"`
	MemUsedBytes        uint64  `json:"mem_used_bytes"`
	DiskReadBps         float64 `json:"disk_read_bps"`
	DiskWriteBps        float64 `json:"disk_write_bps"`
	NICRxBps            float64 `json:"nic_rx_bps"`
	NICTxBps            float64 `json:"nic_tx_bps"`
	P50Ms               float64 `json:"p50_ms"`
	P95Ms               float64 `json:"p95_ms"`
	P99Ms               float64 `json:"p99_ms"`
	// 全局分位：所有 worker 的请求合并后的累计分位（与实时快照同口径）。
	// 每个采样点都带一份，历史回放用它才能和实时曲线对齐；per-slave 分位仍保留用于钻取。
	GlobalP50Ms float64 `json:"global_p50_ms"`
	GlobalP95Ms float64 `json:"global_p95_ms"`
	GlobalP99Ms float64 `json:"global_p99_ms"`
	LimitReason string  `json:"limit_reason"`

	// OSDetail 是 OS 指标的细分部分（CPU/内存分项、磁盘 IO、网卡按接口流向）。
	//
	// monitor 与 worker 都会写：worker 的资源曲线同样需要细分指标做归因
	// （否则只能看到「总 CPU 高」，看不到是 user 还是 iowait）。
	OSDetail map[string]any `json:"os_detail,omitempty"`
}

// MetricsSnapshot 是推送给 SSE 的全局快照。
type MetricsSnapshot struct {
	TaskID            string    `json:"task_id"`
	TaskKind          string    `json:"task_kind,omitempty"`
	Ts                time.Time `json:"ts"`
	TargetConcurrency int       `json:"target_concurrency"`
	ActualConcurrency int       `json:"actual_concurrency"`
	AttemptsTotal     uint64    `json:"attempts_total"`
	AttemptsFailed    uint64    `json:"attempts_failed"`
	CompletedOK       uint64    `json:"completed_ok"`
	CompletedAborted  uint64    `json:"completed_aborted"`
	UploadBps         float64   `json:"upload_bps"`
	DownloadBps       float64   `json:"download_bps"`
	P50Ms             float64   `json:"p50_ms"`
	P95Ms             float64   `json:"p95_ms"`
	P99Ms             float64   `json:"p99_ms"`
	// Destinations 是按目标 host 聚合的流量 Top（最多 20 个）。
	Destinations []protocol.DestinationStat `json:"destinations,omitempty"`
	// MonitorFlows 是 monitor 节点按连接方向聚合的流量 Top。
	MonitorFlows []metrics.SocketFlow `json:"monitor_flows,omitempty"`
	Slaves       []SlaveRuntime       `json:"slaves"`
}

// slaveAgg 保存单个 slave 的上一拍计数，用于速率差分。
type slaveAgg struct {
	prevLoad    metrics.LoadMetrics
	prevAt      time.Time
	uploadBps   float64
	downloadBps float64
}

// Aggregator 汇总所有 slave 的上报。
type Aggregator struct {
	mu       sync.RWMutex
	registry *Registry

	perSlave        map[string]*slaveAgg
	perHist         map[string]*metrics.Histogram
	global          *metrics.Histogram
	perHistRedirect map[string]*metrics.Histogram
	globalRedirect  *metrics.Histogram
	rings           map[string]*ringBuffer
	latest          map[string]protocol.ReportRequest
	targets         map[string]int
	achievable      map[string]int
	peak            map[string]int
	// latestActual 保存每个 (任务, slave) 最近上报的实际并发，用于求全局并发峰值。
	latestActual map[string]map[string]int
	// destinations 是每个 worker 最近一次上报的累计目标流量。
	destinations map[string]map[string]protocol.DestinationStat
}

// NewAggregator 创建聚合器。
func NewAggregator(registry *Registry) *Aggregator {
	return &Aggregator{
		registry:        registry,
		perSlave:        map[string]*slaveAgg{},
		perHist:         map[string]*metrics.Histogram{},
		global:          metrics.NewHistogram(),
		perHistRedirect: map[string]*metrics.Histogram{},
		globalRedirect:  metrics.NewHistogram(),
		rings:           map[string]*ringBuffer{},
		latest:          map[string]protocol.ReportRequest{},
		latestActual:    map[string]map[string]int{},
		targets:         map[string]int{},
		peak:            map[string]int{},
		destinations:    map[string]map[string]protocol.DestinationStat{},
	}
}

// Reset 清空所有任务级聚合状态（延迟 histogram、环形缓冲、峰值等）。
//
// 同一时刻只允许一个任务运行，因此新任务开始时必须重置：
// 否则 p95/p99 会把上一个任务甚至更早任务的尝试一起算进去，且采样点分位
// 从任务一开始就带着历史值。调用前应先把上一任务未落库的采样点 flush 掉。
func (a *Aggregator) Reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.perSlave = map[string]*slaveAgg{}
	a.perHist = map[string]*metrics.Histogram{}
	a.perHistRedirect = map[string]*metrics.Histogram{}
	a.global.Reset()
	a.globalRedirect.Reset()
	a.rings = map[string]*ringBuffer{}
	a.latest = map[string]protocol.ReportRequest{}
	a.latestActual = map[string]map[string]int{}
	a.targets = map[string]int{}
	a.achievable = map[string]int{}
	a.peak = map[string]int{}
	a.destinations = map[string]map[string]protocol.DestinationStat{}
}

// SetTaskConcurrency 记录任务的目标并发。
//
// 「可达成并发」已从 SSE 快照与前端移除（用户决定），这里不再保留死字段。
func (a *Aggregator) SetTaskConcurrency(taskID string, target int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.targets[taskID] = target
}

// Ingest 合并一拍上报。
//
// pending / revoked 的 slave 会被 master 接受上报，但不参与聚合。
func (a *Aggregator) Ingest(rep protocol.ReportRequest) {
	if a.registry != nil {
		rt, ok := a.registry.Get(rep.SlaveID)
		if !ok || rt.State != string(protocol.SlaveStateTrusted) {
			return
		}
		if rt.Role == string(protocol.SlaveRoleMonitor) {
			// monitor 角色：只采集 OS 指标，不混入压测任务的并发/吞吐统计。
			a.ingestMonitor(rep)
			return
		}
	}

	a.mu.Lock()
	agg, ok := a.perSlave[rep.SlaveID]
	if !ok {
		agg = &slaveAgg{}
		a.perSlave[rep.SlaveID] = agg
	}
	load := metrics.LoadMetrics{}
	if rep.Load != nil {
		load = *rep.Load
	}
	// 任务切换时 slave 会重置计数器（累计值归零）——此时把新值当作全新基线，
	// 否则本拍增量会算成 0（丢一拍的量），速率也会算错。
	reset := !agg.prevAt.IsZero() && load.AttemptsTotal < agg.prevLoad.AttemptsTotal

	// 速率由相邻两拍差分得到（禁止 slave 直接上报速率）。
	if !agg.prevAt.IsZero() && !rep.Timestamp.Before(agg.prevAt) {
		dt := rep.Timestamp.Sub(agg.prevAt).Seconds()
		if dt > 0 {
			agg.uploadBps = rateOf(load.BytesUploaded, agg.prevLoad.BytesUploaded, dt) * bitsPerByte
			agg.downloadBps = rateOf(load.BytesDownloaded, agg.prevLoad.BytesDownloaded, dt) * bitsPerByte
		}
	}
	// 本拍增量（落库口径）：累计值之差；计数器归零时，新值整体就是增量。
	deltaTotal := subUint64(load.AttemptsTotal, agg.prevLoad.AttemptsTotal)
	deltaFailed := subUint64(load.AttemptsFailed, agg.prevLoad.AttemptsFailed)
	deltaOK := subUint64(load.CompletedOK, agg.prevLoad.CompletedOK)
	if reset {
		deltaTotal = load.AttemptsTotal
		deltaFailed = load.AttemptsFailed
		deltaOK = load.CompletedOK
	}
	agg.prevLoad = load
	agg.prevAt = rep.Timestamp
	a.latest[rep.SlaveID] = rep
	if len(rep.Destinations) > 0 {
		byHost := make(map[string]protocol.DestinationStat, len(rep.Destinations))
		for _, d := range rep.Destinations {
			byHost[d.Host] = d
		}
		a.destinations[rep.SlaveID] = byHost
	}
	a.mu.Unlock()

	// 合并 histogram 差量：既入全局，也入该 slave 自己的 histogram（供 UI 展示单节点分位）。
	if rep.Latency != nil && rep.Latency.B64 != "" {
		if err := metrics.MergeEncoded(a.global, rep.Latency.B64); err != nil {
			slogWarn("合并延迟差量失败", err)
		}
		a.mu.Lock()
		hist, ok := a.perHist[rep.SlaveID]
		if !ok {
			hist = metrics.NewHistogram()
			a.perHist[rep.SlaveID] = hist
		}
		a.mu.Unlock()
		if err := metrics.MergeEncoded(hist, rep.Latency.B64); err != nil {
			slogWarn("合并单 slave 延迟差量失败", err)
		}
	}

	// 重定向跳的 histogram 差量：独立聚合，不混入主 latency（主口径仍是整链端到端）。
	if rep.RedirectLatency != nil && rep.RedirectLatency.B64 != "" {
		if err := metrics.MergeEncoded(a.globalRedirect, rep.RedirectLatency.B64); err != nil {
			slogWarn("合并重定向延迟差量失败", err)
		}
		a.mu.Lock()
		rHist, ok := a.perHistRedirect[rep.SlaveID]
		if !ok {
			rHist = metrics.NewHistogram()
			a.perHistRedirect[rep.SlaveID] = rHist
		}
		a.mu.Unlock()
		if err := metrics.MergeEncoded(rHist, rep.RedirectLatency.B64); err != nil {
			slogWarn("合并单 slave 重定向延迟差量失败", err)
		}
	}

	if a.registry != nil {
		a.registry.UpdateFromReport(rep)
		a.registry.SetLatency(rep.SlaveID, a.SlaveLatency(rep.SlaveID))
	}

	a.appendPoint(rep, agg, deltaTotal, deltaFailed, deltaOK)
}

// ingestMonitor 处理监控节点的上报：只更新 OS 运行时状态与时序采样点，
// 不参与压测侧的计数、速率与延迟直方图聚合。
func (a *Aggregator) ingestMonitor(rep protocol.ReportRequest) {
	if a.registry != nil {
		a.registry.UpdateFromReport(rep)
	}
	a.appendPoint(rep, &slaveAgg{}, 0, 0, 0)
}

// appendPoint 把一拍数据写入环形缓冲。
func (a *Aggregator) appendPoint(rep protocol.ReportRequest, agg *slaveAgg, deltaTotal, deltaFailed, deltaOK uint64) {
	point := SamplePoint{
		TS:                  rep.Timestamp,
		SlaveID:             rep.SlaveID,
		AttemptsTotal:       agg.prevLoad.AttemptsTotal,
		AttemptsFailed:      agg.prevLoad.AttemptsFailed,
		CompletedOK:         agg.prevLoad.CompletedOK,
		AttemptsTotalDelta:  deltaTotal,
		AttemptsFailedDelta: deltaFailed,
		CompletedOKDelta:    deltaOK,
		UploadBps:           agg.uploadBps,
		DownloadBps:         agg.downloadBps,
	}
	// 延迟分位取该 slave 自己的 histogram 快照。
	//
	// 时序：Ingest 里 histogram 的合并发生在 appendPoint 之前，
	// 因此这里读到的分位已包含本拍。
	//
	// monitor 角色从不向 perHist 合并延迟差量，Snapshot() 返回空值 → 分位为 0，
	// 符合「monitor 不压测」的语义，无需特殊处理。
	if h, ok := a.perHist[rep.SlaveID]; ok && h != nil {
		snap := h.Snapshot()
		point.P50Ms = snap.P50
		point.P95Ms = snap.P95
		point.P99Ms = snap.P99
	}
	// 全局分位：所有 worker 的请求合并后的累计值（与实时 MetricsSnapshot 同口径）。
	if snap := a.global.Snapshot(); snap.Count > 0 {
		point.GlobalP50Ms = snap.P50
		point.GlobalP95Ms = snap.P95
		point.GlobalP99Ms = snap.P99
	}
	if rep.Load != nil {
		point.Actual = rep.Load.ConcurrencyActual
		point.Target = rep.Load.ConcurrencyTarget
	}
	if rep.OS != nil {
		point.CPUPercent = rep.OS.CPUPercent
		point.MemUsedBytes = rep.OS.MemUsedBytes
		point.DiskReadBps = rep.OS.DiskReadBps
		point.DiskWriteBps = rep.OS.DiskWriteBps
		point.NICRxBps = rep.OS.NetRxBps
		point.NICTxBps = rep.OS.NetTxBps
		point.OSDetail = osDetailOf(rep.OS)
	}
	if len(rep.Destinations) > 0 {
		if point.OSDetail == nil {
			point.OSDetail = map[string]any{}
		}
		point.OSDetail["destinations"] = rep.Destinations
	}
	if rep.Local != nil {
		point.LimitReason = rep.Local.LimitReason
	}

	a.mu.Lock()
	key := ringKey(rep.TaskID, rep.SlaveID)
	ring, ok := a.rings[key]
	if !ok {
		ring = newRingBuffer(ringCapacity)
		a.rings[key] = ring
	}
	ring.push(point)
	a.mu.Unlock()

	// 峰值并发必须是**全局求和**后的峰值，而不是某个 slave 的单点峰值。
	//
	// 旧实现直接用 point.Actual（单 slave 值）：9 个 slave 各跑 10 并发时，
	// 峰值会显示 10 而非 90 —— 与实际总并发差一个数量级。
	//
	// 做法：按「各 slave 最近一次上报的实际并发」求和得到当前全局并发，
	// 再用它更新峰值。slave 掉线时其值保持最后上报值（不归零），
	// 避免掉线瞬间把全局并发拉低造成峰值统计偏低。
	if rep.TaskID != "" {
		a.updatePeakConcurrency(rep.TaskID, rep.SlaveID, point.Actual)
	}
}

// osDetailOf 把 OS 指标的细分部分抽成 map（用于采样点落库）。
//
// 只在有实质内容时返回（否则返回 nil，落库为空 JSON）。
func osDetailOf(os *metrics.OSMetrics) map[string]any {
	if os == nil {
		return nil
	}
	detail := map[string]any{
		"cpu_user_percent":     os.CPUUserPercent,
		"cpu_nice_percent":     os.CPUNicePercent,
		"cpu_system_percent":   os.CPUSystemPercent,
		"cpu_iowait_percent":   os.CPUIowaitPercent,
		"cpu_idle_percent":     os.CPUIdlePercent,
		"cpu_softirq_percent":  os.CPUSoftIrqPercent,
		"mem_total_bytes":      os.MemTotalBytes,
		"mem_cache_bytes":      os.MemCacheBytes,
		"mem_buffer_bytes":     os.MemBufferBytes,
		"mem_anon_bytes":       os.MemAnonBytes,
		"mem_slab_bytes":       os.MemSlabBytes,
		"mem_shared_bytes":     os.MemSharedBytes,
		"mem_swap_total_bytes": os.MemSwapTotalBytes,
		"mem_swap_used_bytes":  os.MemSwapUsedBytes,
		"disk_io_util_percent": os.DiskIOUtilPercent,
		"disk_io_ms":           os.DiskIOMs,
		"disk_await_ms":        os.DiskAwaitMs,
		"disk_read_ops":        os.DiskReadOps,
		"disk_write_ops":       os.DiskWriteOps,
		"disk_read_iops":       os.DiskReadIops,
		"disk_write_iops":      os.DiskWriteIops,
		"net_rx_bps":           os.NetRxBps,
		"net_tx_bps":           os.NetTxBps,
	}
	if len(os.NetRxBpsByIface) > 0 {
		detail["net_rx_bps_by_iface"] = os.NetRxBpsByIface
	}
	if len(os.NetTxBpsByIface) > 0 {
		detail["net_tx_bps_by_iface"] = os.NetTxBpsByIface
	}
	detail["net_util_percent"] = os.NetUtilPercent
	detail["net_speed_bps"] = os.NetSpeedBps
	if len(os.NetUtilPercentByIface) > 0 {
		detail["net_util_percent_by_iface"] = os.NetUtilPercentByIface
	}
	if len(os.NetSpeedBpsByIface) > 0 {
		detail["net_speed_bps_by_iface"] = os.NetSpeedBpsByIface
	}
	if len(os.Flows) > 0 {
		detail["flows"] = os.Flows
	}
	return detail
}

// updatePeakConcurrency 用各 slave 的最新实际并发求和，更新任务峰值并发。
func (a *Aggregator) updatePeakConcurrency(taskID, slaveID string, actual int) {
	a.mu.Lock()
	defer a.mu.Unlock()

	// key 是**任务**，内层 map 的键是 slave —— 这样同一任务下所有 slave 的
	// 最新并发会被加到一起，得到「该时刻的总并发」。
	latest, ok := a.latestActual[taskID]
	if !ok {
		latest = map[string]int{}
		a.latestActual[taskID] = latest
	}
	latest[slaveID] = actual

	total := 0
	for _, v := range latest {
		total += v
	}
	if total > a.peak[taskID] {
		a.peak[taskID] = total
	}
}

// Snapshot 返回供 SSE 推送的全局快照。
func (a *Aggregator) Snapshot(taskID string) MetricsSnapshot {
	snap := MetricsSnapshot{
		TaskID: taskID,
		Ts:     time.Now().UTC(),
	}

	a.mu.RLock()
	snap.TargetConcurrency = a.targets[taskID]
	for _, agg := range a.perSlave {
		snap.AttemptsTotal += agg.prevLoad.AttemptsTotal
		snap.AttemptsFailed += agg.prevLoad.AttemptsFailed
		snap.CompletedOK += agg.prevLoad.CompletedOK
		snap.CompletedAborted += agg.prevLoad.CompletedAborted
		snap.UploadBps += agg.uploadBps
		snap.DownloadBps += agg.downloadBps
	}
	a.mu.RUnlock()

	latency := a.GlobalLatency()
	snap.P50Ms = latency.P50
	snap.P95Ms = latency.P95
	snap.P99Ms = latency.P99
	snap.Destinations = a.TopDestinations(20)

	flows := map[string]*metrics.SocketFlow{}
	if a.registry != nil {
		// 只有 trusted 的 slave 参与聚合与展示（pending 仅出现在 slave 列表里）。
		for _, rt := range a.registry.List() {
			if rt.State != string(protocol.SlaveStateTrusted) {
				continue
			}
			snap.Slaves = append(snap.Slaves, rt)
			snap.ActualConcurrency += rt.Actual
			if rt.Role == string(protocol.SlaveRoleMonitor) {
				for _, f := range rt.OS.Flows {
					key := f.Direction + "\x00" + f.Source + "\x00" + f.Destination
					item := flows[key]
					if item == nil {
						copy := f
						item = &copy
						flows[key] = item
					} else {
						item.Bps += f.Bps
						item.Bytes += f.Bytes
					}
				}
			}
		}
	}
	for _, f := range flows {
		snap.MonitorFlows = append(snap.MonitorFlows, *f)
	}
	sort.Slice(snap.MonitorFlows, func(i, j int) bool { return snap.MonitorFlows[i].Bps > snap.MonitorFlows[j].Bps })
	if len(snap.MonitorFlows) > 50 {
		snap.MonitorFlows = snap.MonitorFlows[:50]
	}
	return snap
}

// TopDestinations 返回按 (Tx+Rx) 字节排序的目标 host Top N。
func (a *Aggregator) TopDestinations(n int) []protocol.DestinationStat {
	a.mu.RLock()
	defer a.mu.RUnlock()
	merged := map[string]*protocol.DestinationStat{}
	for _, byHost := range a.destinations {
		for host, d := range byHost {
			item := merged[host]
			if item == nil {
				copy := d
				item = &copy
				merged[host] = item
			} else {
				item.Requests += d.Requests
				item.Failed += d.Failed
				item.TxBytes += d.TxBytes
				item.RxBytes += d.RxBytes
				if d.IP != "" {
					item.IP = d.IP
				}
			}
		}
	}
	out := make([]protocol.DestinationStat, 0, len(merged))
	for _, d := range merged {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		ti := out[i].TxBytes + out[i].RxBytes
		tj := out[j].TxBytes + out[j].RxBytes
		if ti == tj {
			return out[i].Requests > out[j].Requests
		}
		return ti > tj
	})
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// GlobalLatency 返回全局累计分位数快照。
func (a *Aggregator) GlobalLatency() metrics.LatencySnapshot {
	return a.global.Snapshot()
}

// GlobalRedirectLatency 返回重定向跳的全局累计分位数快照（独立桶）。
func (a *Aggregator) GlobalRedirectLatency() metrics.LatencySnapshot {
	return a.globalRedirect.Snapshot()
}

// SlaveRedirectLatency 返回某个 slave 的重定向跳分位数快照。
func (a *Aggregator) SlaveRedirectLatency(slaveID string) metrics.LatencySnapshot {
	a.mu.RLock()
	hist, ok := a.perHistRedirect[slaveID]
	a.mu.RUnlock()
	if !ok {
		return metrics.LatencySnapshot{}
	}
	return hist.Snapshot()
}

// SlaveLatency 返回某个 slave 的累计分位数快照。
func (a *Aggregator) SlaveLatency(slaveID string) metrics.LatencySnapshot {
	a.mu.RLock()
	hist, ok := a.perHist[slaveID]
	a.mu.RUnlock()
	if !ok {
		return metrics.LatencySnapshot{}
	}
	return hist.Snapshot()
}

// PeakConcurrency 返回任务期间观测到的峰值并发。
func (a *Aggregator) PeakConcurrency(taskID string) int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.peak[taskID]
}

// Totals 返回全局累计计数与速率（用于任务汇总）。
func (a *Aggregator) Totals() (attemptsTotal, attemptsFailed, completedOK, completedAborted uint64, uploadBps, downloadBps float64) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, agg := range a.perSlave {
		attemptsTotal += agg.prevLoad.AttemptsTotal
		attemptsFailed += agg.prevLoad.AttemptsFailed
		completedOK += agg.prevLoad.CompletedOK
		completedAborted += agg.prevLoad.CompletedAborted
		uploadBps += agg.uploadBps
		downloadBps += agg.downloadBps
	}
	return
}

// SlaveLoad 返回某个 slave 的最新累计计数。
func (a *Aggregator) SlaveLoad(slaveID string) (metrics.LoadMetrics, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	agg, ok := a.perSlave[slaveID]
	if !ok {
		return metrics.LoadMetrics{}, false
	}
	return agg.prevLoad, true
}

// Series 返回 (taskID, slaveID) 的时序采样点；slaveID 为空时返回全部 slave 的点。
func (a *Aggregator) Series(taskID string, slaveID string, since time.Time) []SamplePoint {
	a.mu.RLock()
	defer a.mu.RUnlock()

	var out []SamplePoint
	for key, ring := range a.rings {
		if !matchRingKey(key, taskID, slaveID) {
			continue
		}
		for _, point := range ring.snapshot() {
			if !since.IsZero() && point.TS.Before(since) {
				continue
			}
			out = append(out, point)
		}
	}
	sortSamples(out)
	return out
}

// TaskIDs 返回有采样点的任务 ID 列表。
func (a *Aggregator) TaskIDs() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	seen := map[string]bool{}
	var out []string
	for key := range a.rings {
		taskID := key
		if i := indexByte(key, '|'); i >= 0 {
			taskID = key[:i]
		}
		if !seen[taskID] {
			seen[taskID] = true
			out = append(out, taskID)
		}
	}
	return out
}

// TakeUnflushed 取出某任务自上次落库以来的新采样点（并推进游标）。
func (a *Aggregator) TakeUnflushed(taskID string) []SamplePoint {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []SamplePoint
	for key, ring := range a.rings {
		if !matchRingKey(key, taskID, "") {
			continue
		}
		out = append(out, ring.takeUnflushed()...)
	}
	return out
}

// indexByte 返回字节在字符串中的首次下标（-1 表示不存在）。
func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}

// LatestReport 返回某个 slave 的最新一拍上报。
func (a *Aggregator) LatestReport(slaveID string) (protocol.ReportRequest, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	rep, ok := a.latest[slaveID]
	return rep, ok
}

// ringPoint 是带绝对序号的采样点（用于「只落库新增点」）。
type ringPoint struct {
	seq   int64
	point SamplePoint
}

// ringBuffer 是固定容量的环形缓冲。
//
// total 是累计写入的点数（绝对序号），flushed 是已落库到的绝对序号，
// 二者之差就是「还没落库的新点」——避免每 10 秒把同一批点重复写一遍。
type ringBuffer struct {
	points  []ringPoint
	next    int
	size    int
	total   int64
	flushed int64
}

// newRingBuffer 创建环形缓冲。
func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{points: make([]ringPoint, 0, capacity), size: capacity}
}

// push 写入一个点（超出容量时覆盖最旧的）。
func (r *ringBuffer) push(p SamplePoint) {
	r.total++
	if len(r.points) < r.size {
		r.points = append(r.points, ringPoint{seq: r.total, point: p})
		return
	}
	r.points[r.next] = ringPoint{seq: r.total, point: p}
	r.next = (r.next + 1) % r.size
}

// snapshot 返回缓冲中的全部点（按写入顺序）。
func (r *ringBuffer) snapshot() []SamplePoint {
	out := make([]SamplePoint, 0, len(r.points))
	for _, rp := range r.ordered() {
		out = append(out, rp.point)
	}
	return out
}

// takeUnflushed 取出尚未落库的新点，并推进落库游标。
func (r *ringBuffer) takeUnflushed() []SamplePoint {
	var out []SamplePoint
	for _, rp := range r.ordered() {
		if rp.seq > r.flushed {
			out = append(out, rp.point)
		}
	}
	if n := len(r.points); n > 0 {
		r.flushed = r.points[(r.next+n-1)%n].seq
	}
	return out
}

// ordered 按写入顺序返回缓冲中的点。
func (r *ringBuffer) ordered() []ringPoint {
	if len(r.points) < r.size {
		out := make([]ringPoint, len(r.points))
		copy(out, r.points)
		return out
	}
	out := make([]ringPoint, 0, r.size)
	out = append(out, r.points[r.next:]...)
	out = append(out, r.points[:r.next]...)
	return out
}

// ringKey 返回环形缓冲的键。
func ringKey(taskID, slaveID string) string {
	return taskID + "|" + slaveID
}

// matchRingKey 判断环形缓冲的键是否匹配查询条件。
func matchRingKey(key, taskID, slaveID string) bool {
	for i := 0; i < len(key); i++ {
		if key[i] == '|' {
			if key[:i] != taskID {
				return false
			}
			if slaveID == "" {
				return true
			}
			return key[i+1:] == slaveID
		}
	}
	return false
}

// subUint64 返回两数之差（防止计数器回退时下溢）。
func subUint64(cur, prev uint64) uint64 {
	if cur <= prev {
		return 0
	}
	return cur - prev
}

// rateOf 计算两次累计值之间的速率。
func rateOf(cur, prev uint64, dt float64) float64 {
	if cur < prev || dt <= 0 {
		return 0
	}
	return float64(cur-prev) / dt
}
