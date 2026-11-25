// Package metrics 定义 master 与 slave 共享的指标数据结构。
//
// 本包不依赖任何其他内部包（架构文档 §1.1 规则 1 的下游基础）。
package metrics

// OSMetrics 是 slave 宿主机的采样值（直读 /proc，宿主视角，无容器感知）。
type OSMetrics struct {
	CPUPercent    float64 `json:"cpu_percent"` // 全核利用率百分比 0-100
	MemTotalBytes uint64  `json:"mem_total_bytes"`
	MemUsedBytes  uint64  `json:"mem_used_bytes"` // total - available
	DiskReadBps   float64 `json:"disk_read_bps"`  // 全部块设备读速率（bit/s）
	DiskWriteBps  float64 `json:"disk_write_bps"` // 全部块设备写速率（bit/s）
	NetRxBps      float64 `json:"net_rx_bps"`     // 网卡汇总 RX（bit/s）
	NetTxBps      float64 `json:"net_tx_bps"`     // 网卡汇总 TX（bit/s）

	// CPU 细分（百分比，0-100）。各项来自 /proc/stat 的分项差分。
	CPUUserPercent    float64 `json:"cpu_user_percent"`
	CPUNicePercent    float64 `json:"cpu_nice_percent"`
	CPUSystemPercent  float64 `json:"cpu_system_percent"`
	CPUIowaitPercent  float64 `json:"cpu_iowait_percent"`
	CPUIdlePercent    float64 `json:"cpu_idle_percent"`
	CPUSoftIrqPercent float64 `json:"cpu_softirq_percent"`

	// 内存细分（字节）。
	MemCacheBytes     uint64 `json:"mem_cache_bytes"`
	MemBufferBytes    uint64 `json:"mem_buffer_bytes"`
	MemAnonBytes      uint64 `json:"mem_anon_bytes"`
	MemSlabBytes      uint64 `json:"mem_slab_bytes"`
	MemSharedBytes    uint64 `json:"mem_shared_bytes"`
	MemSwapTotalBytes uint64 `json:"mem_swap_total_bytes"`
	MemSwapUsedBytes  uint64 `json:"mem_swap_used_bytes"`

	// 磁盘 IO 利用率与延迟。
	DiskIOUtilPercent float64 `json:"disk_io_util_percent"` // %util（0-100）
	DiskIOMs          float64 `json:"disk_io_ms"`           // 本拍设备忙碌毫秒
	DiskAwaitMs       float64 `json:"disk_await_ms"`        // 平均 IO 等待（毫秒）
	DiskReadOps       uint64  `json:"disk_read_ops"`
	DiskWriteOps      uint64  `json:"disk_write_ops"`
	DiskReadIops      float64 `json:"disk_read_iops"`  // 读 IOPS（次/秒）
	DiskWriteIops     float64 `json:"disk_write_iops"` // 写 IOPS（次/秒）

	// 网卡按接口的流向（bit/s）。键为接口名。
	NetRxBpsByIface map[string]float64 `json:"net_rx_bps_by_iface,omitempty"`
	NetTxBpsByIface map[string]float64 `json:"net_tx_bps_by_iface,omitempty"`

	// 网卡利用率（%，(RX+TX)/链路速率）。链路速率从 /sys/class/net/<iface>/speed 读取；
	// bond 接口会回退到各 slave 速率之和；速率未知时为 0。
	NetUtilPercent        float64            `json:"net_util_percent"`
	NetSpeedBps           uint64             `json:"net_speed_bps"`
	NetUtilPercentByIface map[string]float64 `json:"net_util_percent_by_iface,omitempty"`
	NetSpeedBpsByIface    map[string]uint64  `json:"net_speed_bps_by_iface,omitempty"`

	// Flows 是 monitor 节点按 TCP 连接聚合的入站/出站流量 Top（仅 monitor 采集）。
	Flows []SocketFlow `json:"flows,omitempty"`
}

// SocketFlow 是一条 monitor 节点上的连接方向流量。
type SocketFlow struct {
	Direction   string  `json:"direction"` // inbound|outbound
	Source      string  `json:"source"`
	Destination string  `json:"destination"`
	Bps         float64 `json:"bps"`
	Bytes       uint64  `json:"bytes"`
}

// LoadMetrics 是压测侧累计量。计数为**单调递增累计值**，速率由 master 用相邻两拍差分得到。
type LoadMetrics struct {
	// 尝试级：每一次 HTTP 尝试都 +1
	AttemptsTotal    uint64 `json:"attempts_total"`
	AttemptsFailed   uint64 `json:"attempts_failed"`
	UploadAttempts   uint64 `json:"upload_attempts"`
	DownloadAttempts uint64 `json:"download_attempts"`

	// 完成级：一个逻辑操作（上传或下载）最终成功才 +1
	CompletedOK         uint64 `json:"completed_ok"`
	CompletedAborted    uint64 `json:"completed_aborted"` // 停止时仍在重试而被中止的操作
	UploadCompletedOK   uint64 `json:"upload_completed_ok"`
	DownloadCompletedOK uint64 `json:"download_completed_ok"`

	// 字节与状态码
	BytesUploaded   uint64            `json:"bytes_uploaded"`   // 请求体字节（流向 Artifactory）
	BytesDownloaded uint64            `json:"bytes_downloaded"` // 响应体字节
	StatusCodes     map[string]uint64 `json:"status_codes"`     // "200" / "404" / "500" / "err"（传输层错误）

	// 并发
	ConcurrencyActual int `json:"concurrency_actual"` // 实际并发（活跃槽位数）
	ConcurrencyTarget int `json:"concurrency_target"` // slave 当前的目标并发（= master 下发的配额）
}

// BandwidthMetrics 是带宽口径。方向以 Artifactory 为基准：
// 上传 = 流向 Artifactory = slave 的网卡 TX；下载 = 离开 Artifactory = slave 的网卡 RX。
// NICRx/NICTx 是全网卡总量（含其他进程流量），带宽限流用的是 NICRx+NICTx。
//
// 单位：所有速率字段一律 **bit/s**（与 BandwidthLimitBps 同量纲，可直接比较）。
type BandwidthMetrics struct {
	UploadBps   float64 `json:"upload_bps"`   // 正值（bit/s）
	DownloadBps float64 `json:"download_bps"` // 正值（bit/s，UI 展示时取负画在 0 轴下方）
	NICRxBps    float64 `json:"nic_rx_bps"`   // 网卡总 RX（bit/s，含其他进程流量）
	NICTxBps    float64 `json:"nic_tx_bps"`   // 网卡总 TX（bit/s，含其他进程流量）
}

// LatencySnapshot 是某时刻的累计分位数快照（毫秒）。
type LatencySnapshot struct {
	Count uint64  `json:"count"`
	P50   float64 `json:"p50_ms"`
	P95   float64 `json:"p95_ms"`
	P99   float64 `json:"p99_ms"`
	P999  float64 `json:"p999_ms"`
	Max   float64 `json:"max_ms"`
}
