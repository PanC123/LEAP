package protocol

import (
	"time"

	"github.com/PanC123/LEAP/internal/metrics"
)

// ReportRequest 是一拍上报（心跳与指标合并为一拍）。
type ReportRequest struct {
	SlaveID         string                    `json:"slave_id"`
	Seq             uint64                    `json:"seq"` // 单调递增，master 据此检测丢包/乱序
	Timestamp       time.Time                 `json:"timestamp"`
	Role            string                    `json:"role"`
	TaskID          string                    `json:"task_id,omitempty"`
	Phase           string                    `json:"phase,omitempty"` // idle|upload|download|mixed|baseline|stopping|done
	OS              *metrics.OSMetrics        `json:"os,omitempty"`
	Load            *metrics.LoadMetrics      `json:"load,omitempty"`
	Bandwidth       *metrics.BandwidthMetrics `json:"bandwidth,omitempty"`
	Latency         *LatencyDelta             `json:"latency,omitempty"`
	RedirectLatency *LatencyDelta             `json:"redirect_latency,omitempty"` // 重定向跳的延迟差量（独立桶）
	Local           *LocalState               `json:"local,omitempty"`
	Files           []FileInfo                `json:"files,omitempty"` // 仅「重连后首次上报」与「任务启动」时全量带
	// Destinations 是本任务累计的按目标主机流量（worker 每次上报全量，主机数量有限）。
	Destinations []DestinationStat `json:"destinations,omitempty"`
	// Requests 是开启请求明细后，本拍新增的请求记录（增量）。
	Requests []RequestRecord `json:"requests,omitempty"`
	CmdAck   uint64          `json:"cmd_ack"` // 已执行的指令版本
	Error    string          `json:"error,omitempty"`
	// Cleanup 是 slave 最近一次本地文件清理结果（重复上报直到下一次清理）。
	Cleanup *CleanupResult `json:"cleanup,omitempty"`
}

// CleanupResult 是 slave 执行一次本地文件清理后的结果。
type CleanupResult struct {
	CleanupID    string    `json:"cleanup_id"`
	BeforeUnix   int64     `json:"before_unix"`
	FilesRemoved int64     `json:"files_removed"`
	BytesFreed   int64     `json:"bytes_freed"`
	At           time.Time `json:"at"`
	Error        string    `json:"error,omitempty"`
}

// DestinationStat 是按目标 host 聚合的累计流量（任务内）。
type DestinationStat struct {
	Host     string `json:"host"`
	IP       string `json:"ip,omitempty"`
	Requests uint64 `json:"requests"`
	Failed   uint64 `json:"failed"`
	TxBytes  uint64 `json:"tx_bytes"`
	RxBytes  uint64 `json:"rx_bytes"`
}

// RequestRecord 是一条可选的请求明细（只在设置开启时上报）。
type RequestRecord struct {
	TS         time.Time `json:"ts"`
	Direction  string    `json:"direction"`
	Method     string    `json:"method"`
	URL        string    `json:"url"`
	Host       string    `json:"host"`
	IP         string    `json:"ip,omitempty"`
	Status     int       `json:"status"`
	DurationMs float64   `json:"duration_ms"`
	Bytes      int64     `json:"bytes"`
	Error      string    `json:"error,omitempty"`
}

// ReportResponse 是一拍上报的应答。
type ReportResponse struct {
	Accepted   bool   `json:"accepted"`
	State      string `json:"state"` // 回传当前状态，slave 据此感知被信任/被吊销
	NextPollMs int    `json:"next_poll_ms,omitempty"`
}

// LatencyDelta 是 histogram 差量。
// B64 为 hdrhistogram V2 压缩编码的 base64 串（hdrhistogram.Encode(V2CompressedEncodingCookieBase)）。
type LatencyDelta struct {
	B64   string `json:"b64"`
	Count uint64 `json:"count"`
}

// LocalState 是 slave 本地状态与约束快照，master 只用它做展示，不参与配额计算。
type LocalState struct {
	FilesReady        int     `json:"files_ready"`    // 已就绪文件数
	FilesPlanned      int     `json:"files_planned"`  // 本任务计划的文件数
	FilesUploaded     int     `json:"files_uploaded"` // 内容库中「已成功上传过」的文件数（去重风险）
	PoolBytes         int64   `json:"pool_bytes"`     // 内容库累计占用字节
	DiskTotalBytes    uint64  `json:"disk_total_bytes"`
	DiskUsedBytes     uint64  `json:"disk_used_bytes"`
	DiskWatermark     float64 `json:"disk_watermark"` // 0.90
	LocalCap          int     `json:"local_cap"`      // 三项约束算出的本地上限
	LimitReason       string  `json:"limit_reason"`   // none|files|disk|bandwidth
	NICBps            float64 `json:"nic_bps"`        // 网卡总流量实测（bit/s，2s 移动平均）
	BandwidthLimitBps uint64  `json:"bandwidth_limit_bps"`
	BandwidthLocked   bool    `json:"bandwidth_locked"`
}

// FileInfo 是文件池中的一个文件。
type FileInfo struct {
	Index    int    `json:"index"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Uploaded bool   `json:"uploaded"` // 已有上传标记（会命中 Artifactory 内容去重）
}
