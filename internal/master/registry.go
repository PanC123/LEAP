package master

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/PanC123/LEAP/internal/crypt"
	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/storage"
)

// 错误哨兵。
var (
	// ErrSlaveNotFound 表示 slave 不存在。
	ErrSlaveNotFound = errors.New("slave 不存在")
	// ErrSlaveRevoked 表示 slave 已被吊销。
	ErrSlaveRevoked = errors.New("slave 已被吊销")
	// ErrSlaveNotTrusted 表示 slave 尚未被信任。
	ErrSlaveNotTrusted = errors.New("slave 尚未被信任")
	// ErrSlaveNotRevoked 表示 slave 尚未吊销，不能直接删除。
	ErrSlaveNotRevoked = errors.New("slave 尚未吊销，请先吊销再删除")
)

// 默认超时参数。
const (
	// DefaultOfflineTimeout 是掉线判定时长（15s）。
	DefaultOfflineTimeout = 15 * time.Second
	// DefaultTrustFirst 表示新接入的 slave 自动转为 trusted。
	DefaultTrustFirst = true
)

// SlaveRuntime 是 master 侧一个 slave 的完整运行时状态（聚合 + 注册信息的合集）。
type SlaveRuntime struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Hostname string `json:"hostname"`
	// Name 是用户自定义的名称（可在「slave 管理」页设置）。
	// 为空时前端回落到主机名，再回落到 slave id。
	Name         string    `json:"name"`
	AgentVersion string    `json:"agent_version"`
	Role         string    `json:"role"`
	State        string    `json:"state"` // pending|trusted|revoked
	Online       bool      `json:"online"`
	LastSeen     time.Time `json:"last_seen"`
	FirstSeen    time.Time `json:"first_seen"`
	Weight       int       `json:"weight"`
	// BandwidthLimitBps 是该 slave 的带宽上限覆盖（bit/s）；0 = 继承全局缺省。
	BandwidthLimitBps uint64 `json:"bandwidth_limit_bps"`
	// DiskWatermark 是该 slave 的磁盘水位（默认 0.90）。
	DiskWatermark float64 `json:"disk_watermark"`
	Quota         int     `json:"quota"`     // 本轮分配的配额
	Target        int     `json:"target"`    // = Quota（master 下发的目标并发）
	Actual        int     `json:"actual"`    // slave 上报的实际并发
	LocalCap      int     `json:"local_cap"` // slave 上报的本地上限
	LimitReason   string  `json:"limit_reason"`
	CmdVersion    uint64  `json:"cmd_version"`
	CmdAck        uint64  `json:"cmd_ack"`
	OS            struct {
		CPUPercent    float64 `json:"cpu_percent"`
		MemTotalBytes uint64  `json:"mem_total_bytes"`
		MemUsedBytes  uint64  `json:"mem_used_bytes"`
		DiskReadBps   float64 `json:"disk_read_bps"`
		DiskWriteBps  float64 `json:"disk_write_bps"`
		NetRxBps      float64 `json:"net_rx_bps"`
		NetTxBps      float64 `json:"net_tx_bps"`

		// CPU 细分（百分比）。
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
		DiskIOUtilPercent float64 `json:"disk_io_util_percent"`
		DiskIOMs          float64 `json:"disk_io_ms"`
		DiskAwaitMs       float64 `json:"disk_await_ms"`
		DiskReadOps       uint64  `json:"disk_read_ops"`
		DiskWriteOps      uint64  `json:"disk_write_ops"`
		DiskReadIops      float64 `json:"disk_read_iops"`
		DiskWriteIops     float64 `json:"disk_write_iops"`

		// 网卡按接口的流向（bit/s）。
		NetRxBpsByIface map[string]float64 `json:"net_rx_bps_by_iface,omitempty"`
		NetTxBpsByIface map[string]float64 `json:"net_tx_bps_by_iface,omitempty"`

		NetUtilPercent        float64              `json:"net_util_percent"`
		NetSpeedBps           uint64               `json:"net_speed_bps"`
		NetUtilPercentByIface map[string]float64   `json:"net_util_percent_by_iface,omitempty"`
		NetSpeedBpsByIface    map[string]uint64    `json:"net_speed_bps_by_iface,omitempty"`
		Flows                 []metrics.SocketFlow `json:"flows,omitempty"`
	} `json:"os"`
	Load struct {
		AttemptsTotal     uint64 `json:"attempts_total"`
		AttemptsFailed    uint64 `json:"attempts_failed"`
		CompletedOK       uint64 `json:"completed_ok"`
		CompletedAborted  uint64 `json:"completed_aborted"`
		BytesUploaded     uint64 `json:"bytes_uploaded"`
		BytesDownloaded   uint64 `json:"bytes_downloaded"`
		ConcurrencyActual int    `json:"concurrency_actual"`
		ConcurrencyTarget int    `json:"concurrency_target"`
	} `json:"load"`
	Bandwidth struct {
		UploadBps   float64 `json:"upload_bps"`   // bit/s
		DownloadBps float64 `json:"download_bps"` // bit/s
		NICRxBps    float64 `json:"nic_rx_bps"`   // bit/s
		NICTxBps    float64 `json:"nic_tx_bps"`   // bit/s
	} `json:"bandwidth"`
	Latency struct {
		Count uint64  `json:"count"`
		P50   float64 `json:"p50_ms"`
		P95   float64 `json:"p95_ms"`
		P99   float64 `json:"p99_ms"`
		P999  float64 `json:"p999_ms"`
		Max   float64 `json:"max_ms"`
	} `json:"latency"`
	LastReport time.Time `json:"last_report"`
	// Cleanup 是 slave 最近一次本地文件清理结果（由 report 携带）。
	Cleanup *protocol.CleanupResult `json:"cleanup,omitempty"`

	// tokenHash 是该 slave 专属 token 的哈希（不参与 JSON 序列化）。
	tokenHash string
}

// Registry 管理 slave 注册表与凭据。
type Registry struct {
	mu             sync.RWMutex
	slaves         map[string]*SlaveRuntime
	byToken        map[string]string // token 哈希 → slaveID
	store          *storage.Store
	trustFirst     bool
	bootstrapHash  string
	offlineTimeout time.Duration
}

// NewRegistry 创建注册表并从数据库恢复已有 slave。
func NewRegistry(store *storage.Store, trustFirst bool) (*Registry, error) {
	r := &Registry{
		slaves:         map[string]*SlaveRuntime{},
		byToken:        map[string]string{},
		store:          store,
		trustFirst:     trustFirst,
		offlineTimeout: DefaultOfflineTimeout,
	}
	if err := r.load(); err != nil {
		return nil, err
	}
	hash, err := store.BootstrapTokenHash()
	if err == nil {
		r.bootstrapHash = hash
	}
	return r, nil
}

// load 从数据库恢复 slave 注册表。
func (r *Registry) load() error {
	rows, err := r.store.ListSlaves()
	if err != nil {
		return err
	}
	for _, row := range rows {
		rt := &SlaveRuntime{
			ID:                row.ID,
			Label:             row.Label,
			Hostname:          row.Hostname,
			Name:              row.Name,
			AgentVersion:      row.AgentVersion,
			Role:              row.Role,
			State:             row.State,
			FirstSeen:         row.FirstSeenAt,
			LastSeen:          row.LastSeenAt,
			Weight:            row.Weight,
			BandwidthLimitBps: uint64(row.BandwidthLimitBps),
			DiskWatermark:     row.DiskWatermark,
			tokenHash:         row.TokenHash,
		}
		if rt.DiskWatermark <= 0 || rt.DiskWatermark > 1 {
			rt.DiskWatermark = 0.90
		}
		r.slaves[row.ID] = rt
		r.byToken[row.TokenHash] = row.ID
	}
	return nil
}

// IsBootstrapToken 判断 token 是否为引导码。
func (r *Registry) IsBootstrapToken(token string) bool {
	if token == "" {
		return false
	}
	r.mu.RLock()
	hash := r.bootstrapHash
	r.mu.RUnlock()
	if hash == "" {
		// 引导码可能尚未生成（首次启动），回落到数据库查询。
		stored, err := r.store.BootstrapTokenHash()
		if err != nil {
			return false
		}
		r.mu.Lock()
		r.bootstrapHash = stored
		r.mu.Unlock()
		hash = stored
	}
	return crypt.EqualConstantTime(hash, crypt.HashToken(token))
}

// RegisterByBootstrap 用引导码注册一个新 slave，并下发其专属 token。
func (r *Registry) RegisterByBootstrap(req protocol.RegisterRequest) (protocol.RegisterResponse, error) {
	token, err := crypt.NewToken()
	if err != nil {
		return protocol.RegisterResponse{}, err
	}
	id, err := crypt.NewID("slv")
	if err != nil {
		return protocol.RegisterResponse{}, err
	}
	now := time.Now().UTC()
	state := string(protocol.SlaveStatePending)
	trustedAt := (*time.Time)(nil)
	if r.trustFirst {
		state = string(protocol.SlaveStateTrusted)
		trustedAt = &now
	}

	row := storage.SlaveRow{
		ID:                id,
		Label:             req.Hostname,
		Hostname:          req.Hostname,
		OS:                req.OS,
		Arch:              req.Arch,
		Role:              req.Role,
		State:             state,
		TokenHash:         crypt.HashToken(token),
		Weight:            1,
		BandwidthLimitBps: 0,
		DiskWatermark:     0.90,
		CPUCores:          req.CPUCores,
		MemTotalBytes:     int64(req.MemTotalBytes),
		AgentVersion:      req.AgentVersion,
		FirstSeenAt:       now,
		LastSeenAt:        now,
		TrustedAt:         trustedAt,
	}
	if err := r.store.UpsertSlave(row); err != nil {
		return protocol.RegisterResponse{}, err
	}

	rt := &SlaveRuntime{
		ID:                id,
		Label:             req.Hostname,
		Hostname:          req.Hostname,
		AgentVersion:      req.AgentVersion,
		Role:              req.Role,
		State:             state,
		Online:            true,
		FirstSeen:         now,
		LastSeen:          now,
		Weight:            1,
		BandwidthLimitBps: uint64(row.BandwidthLimitBps),
		DiskWatermark:     row.DiskWatermark,
		tokenHash:         row.TokenHash,
	}
	if rt.DiskWatermark <= 0 || rt.DiskWatermark > 1 {
		rt.DiskWatermark = 0.90
	}
	r.mu.Lock()
	r.slaves[id] = rt
	r.byToken[row.TokenHash] = id
	r.mu.Unlock()

	slog.Info("slave 接入", "slave_id", id, "state", state, "hostname", req.Hostname)
	return protocol.RegisterResponse{
		SlaveID: id,
		Token:   token,
		State:   state,
		Version: protocol.Version,
	}, nil
}

// RegisterByToken 用专属 token 重新接入（不下发 token）。
func (r *Registry) RegisterByToken(req protocol.RegisterRequest, token string) (protocol.RegisterResponse, error) {
	hash := crypt.HashToken(token)
	r.mu.RLock()
	id, ok := r.byToken[hash]
	r.mu.RUnlock()
	if !ok {
		return protocol.RegisterResponse{}, ErrSlaveNotFound
	}

	r.mu.Lock()
	rt, ok := r.slaves[id]
	if !ok {
		r.mu.Unlock()
		return protocol.RegisterResponse{}, ErrSlaveNotFound
	}
	rt.LastSeen = time.Now().UTC()
	rt.Hostname = req.Hostname
	rt.AgentVersion = req.AgentVersion
	rt.Online = true
	state := rt.State
	r.mu.Unlock()
	if err := r.store.UpdateSlaveAgentVersion(id, req.AgentVersion); err != nil {
		return protocol.RegisterResponse{}, err
	}

	if state == string(protocol.SlaveStateRevoked) {
		return protocol.RegisterResponse{}, ErrSlaveRevoked
	}
	return protocol.RegisterResponse{SlaveID: id, State: state, Version: protocol.Version}, nil
}

// Authenticate 用 token 找到 slave 及其状态。
func (r *Registry) Authenticate(token string) (slaveID string, state string, ok bool) {
	if token == "" {
		return "", "", false
	}
	hash := crypt.HashToken(token)
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, found := r.byToken[hash]
	if !found {
		return "", "", false
	}
	rt, found := r.slaves[id]
	if !found {
		return "", "", false
	}
	return id, rt.State, true
}

// Trust 把 slave 转为 trusted。
func (r *Registry) Trust(slaveID string) error {
	now := time.Now().UTC()
	r.mu.Lock()
	rt, ok := r.slaves[slaveID]
	if !ok {
		r.mu.Unlock()
		return ErrSlaveNotFound
	}
	rt.State = string(protocol.SlaveStateTrusted)
	r.mu.Unlock()

	if err := r.store.SetSlaveState(slaveID, string(protocol.SlaveStateTrusted), now); err != nil {
		return err
	}
	slog.Info("slave 已信任", "slave_id", slaveID, "state", protocol.SlaveStateTrusted)
	return nil
}

// Revoke 吊销 slave（其专属 token 立即失效）。
func (r *Registry) Revoke(slaveID string) error {
	now := time.Now().UTC()
	r.mu.Lock()
	rt, ok := r.slaves[slaveID]
	if !ok {
		r.mu.Unlock()
		return ErrSlaveNotFound
	}
	rt.State = string(protocol.SlaveStateRevoked)
	rt.Online = false
	// 保留 token → slave 的映射，使被吊销的 slave 得到 403（而非 401），
	// 便于其明确知道「被吊销」而不是「token 无效」。
	r.mu.Unlock()

	if err := r.store.SetSlaveState(slaveID, string(protocol.SlaveStateRevoked), now); err != nil {
		return err
	}
	slog.Info("slave 已吊销", "slave_id", slaveID, "state", protocol.SlaveStateRevoked)
	return nil
}

// Purge 彻底删除一个已吊销的 slave。
//
// 必须先吊销：吊销会保留 token→slave 映射，使仍在线的 slave 收到 403；
// 删除后记录与 token 映射都移除，该 slave 若重新启动会走引导码重新注册
// （成为一个新的 pending 节点），因此请确认对应进程已停止后再删除。
func (r *Registry) Purge(slaveID string) error {
	r.mu.Lock()
	rt, ok := r.slaves[slaveID]
	if !ok {
		r.mu.Unlock()
		return ErrSlaveNotFound
	}
	if rt.State != string(protocol.SlaveStateRevoked) {
		r.mu.Unlock()
		return ErrSlaveNotRevoked
	}
	tokenHash := rt.tokenHash
	r.mu.Unlock()

	if err := r.store.DeleteSlave(slaveID); err != nil {
		return err
	}

	r.mu.Lock()
	delete(r.slaves, slaveID)
	if tokenHash != "" {
		delete(r.byToken, tokenHash)
	}
	r.mu.Unlock()
	slog.Info("slave 已删除", "slave_id", slaveID)
	return nil
}

// List 返回全部 slave 状态。
func (r *Registry) List() []SlaveRuntime {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]SlaveRuntime, 0, len(r.slaves))
	for _, rt := range r.slaves {
		out = append(out, *rt)
	}
	return out
}

// Get 按 ID 返回 slave 状态。
func (r *Registry) Get(slaveID string) (SlaveRuntime, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rt, ok := r.slaves[slaveID]
	if !ok {
		return SlaveRuntime{}, false
	}
	return *rt, true
}

// MarkSeen 标记 slave 刚刚上报过。
func (r *Registry) MarkSeen(slaveID string) {
	now := time.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	if rt, ok := r.slaves[slaveID]; ok {
		rt.LastSeen = now
		rt.Online = true
	}
}

// SetWeight 设置 slave 权重。
func (r *Registry) SetWeight(slaveID string, w int) error {
	if w < 0 {
		w = 0
	}
	r.mu.Lock()
	rt, ok := r.slaves[slaveID]
	if !ok {
		r.mu.Unlock()
		return ErrSlaveNotFound
	}
	rt.Weight = w
	r.mu.Unlock()
	return r.store.SetSlaveWeight(slaveID, w)
}

// SetName 设置 slave 的用户自定义名称（图表图例显示用）。
//
// 空名称表示清除自定义名，前端会回落到主机名。
func (r *Registry) SetName(slaveID string, name string) error {
	name = strings.TrimSpace(name)
	r.mu.Lock()
	rt, ok := r.slaves[slaveID]
	if !ok {
		r.mu.Unlock()
		return ErrSlaveNotFound
	}
	rt.Name = name
	r.mu.Unlock()
	return r.store.SetSlaveName(slaveID, name)
}

// SetSettings 设置 slave 的本地设置（带宽上限与磁盘水位）。
func (r *Registry) SetSettings(slaveID string, bandwidthLimitBps uint64, watermark float64) error {
	r.mu.Lock()
	rt, ok := r.slaves[slaveID]
	if ok {
		rt.BandwidthLimitBps = bandwidthLimitBps
		rt.DiskWatermark = watermark
	}
	r.mu.Unlock()
	if !ok {
		return ErrSlaveNotFound
	}
	return r.store.SetSlaveSettings(slaveID, bandwidthLimitBps, watermark)
}

// EvenWeights 一键均分权重。
func (r *Registry) EvenWeights(slaveIDs []string) error {
	for _, id := range slaveIDs {
		if err := r.SetWeight(id, 1); err != nil {
			return err
		}
	}
	return nil
}

// SetOfflineTimeout 设置离线判定时长。
func (r *Registry) SetOfflineTimeout(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.offlineTimeout = d
}

// SetLastSeen 直接设置最后上报时间（测试与数据修复用）。
func (r *Registry) SetLastSeen(slaveID string, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rt, ok := r.slaves[slaveID]; ok {
		rt.LastSeen = at
	}
}

// Offline 返回掉线的 slave（超过离线判定时长未上报）。
func (r *Registry) Offline() []SlaveRuntime {
	cutoff := time.Now().Add(-r.offlineTimeout)
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []SlaveRuntime
	for _, rt := range r.slaves {
		if rt.LastSeen.Before(cutoff) {
			out = append(out, *rt)
		}
	}
	return out
}

// RefreshOnline 依据最后上报时间刷新在线状态。
func (r *Registry) RefreshOnline() {
	cutoff := time.Now().Add(-r.offlineTimeout)
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rt := range r.slaves {
		rt.Online = !rt.LastSeen.Before(cutoff)
	}
}

// UpdateFromReport 用一拍上报刷新 slave 的运行时状态。
func (r *Registry) UpdateFromReport(rep protocol.ReportRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rt, ok := r.slaves[rep.SlaveID]
	if !ok {
		return
	}
	rt.LastSeen = rep.Timestamp
	rt.LastReport = rep.Timestamp
	rt.Online = true
	if rep.Cleanup != nil {
		cleanup := *rep.Cleanup
		rt.Cleanup = &cleanup
	}
	if rep.CmdAck > rt.CmdAck {
		rt.CmdAck = rep.CmdAck
	}
	if rep.OS != nil {
		rt.OS.CPUPercent = rep.OS.CPUPercent
		rt.OS.MemTotalBytes = rep.OS.MemTotalBytes
		rt.OS.MemUsedBytes = rep.OS.MemUsedBytes
		rt.OS.DiskReadBps = rep.OS.DiskReadBps
		rt.OS.DiskWriteBps = rep.OS.DiskWriteBps
		rt.OS.NetRxBps = rep.OS.NetRxBps
		rt.OS.NetTxBps = rep.OS.NetTxBps

		rt.OS.CPUUserPercent = rep.OS.CPUUserPercent
		rt.OS.CPUNicePercent = rep.OS.CPUNicePercent
		rt.OS.CPUSystemPercent = rep.OS.CPUSystemPercent
		rt.OS.CPUIowaitPercent = rep.OS.CPUIowaitPercent
		rt.OS.CPUIdlePercent = rep.OS.CPUIdlePercent
		rt.OS.CPUSoftIrqPercent = rep.OS.CPUSoftIrqPercent

		rt.OS.MemCacheBytes = rep.OS.MemCacheBytes
		rt.OS.MemBufferBytes = rep.OS.MemBufferBytes
		rt.OS.MemAnonBytes = rep.OS.MemAnonBytes
		rt.OS.MemSlabBytes = rep.OS.MemSlabBytes
		rt.OS.MemSharedBytes = rep.OS.MemSharedBytes
		rt.OS.MemSwapTotalBytes = rep.OS.MemSwapTotalBytes
		rt.OS.MemSwapUsedBytes = rep.OS.MemSwapUsedBytes

		rt.OS.DiskIOUtilPercent = rep.OS.DiskIOUtilPercent
		rt.OS.DiskIOMs = rep.OS.DiskIOMs
		rt.OS.DiskAwaitMs = rep.OS.DiskAwaitMs
		rt.OS.DiskReadOps = rep.OS.DiskReadOps
		rt.OS.DiskWriteOps = rep.OS.DiskWriteOps
		rt.OS.DiskReadIops = rep.OS.DiskReadIops
		rt.OS.DiskWriteIops = rep.OS.DiskWriteIops

		if len(rep.OS.NetRxBpsByIface) > 0 {
			rt.OS.NetRxBpsByIface = rep.OS.NetRxBpsByIface
		}
		if len(rep.OS.NetTxBpsByIface) > 0 {
			rt.OS.NetTxBpsByIface = rep.OS.NetTxBpsByIface
		}

		rt.OS.NetUtilPercent = rep.OS.NetUtilPercent
		rt.OS.NetSpeedBps = rep.OS.NetSpeedBps
		if len(rep.OS.NetUtilPercentByIface) > 0 {
			rt.OS.NetUtilPercentByIface = rep.OS.NetUtilPercentByIface
		}
		if len(rep.OS.NetSpeedBpsByIface) > 0 {
			rt.OS.NetSpeedBpsByIface = rep.OS.NetSpeedBpsByIface
		}
		if len(rep.OS.Flows) > 0 {
			rt.OS.Flows = rep.OS.Flows
		}
	}
	if rep.Load != nil {
		rt.Load.AttemptsTotal = rep.Load.AttemptsTotal
		rt.Load.AttemptsFailed = rep.Load.AttemptsFailed
		rt.Load.CompletedOK = rep.Load.CompletedOK
		rt.Load.CompletedAborted = rep.Load.CompletedAborted
		rt.Load.BytesUploaded = rep.Load.BytesUploaded
		rt.Load.BytesDownloaded = rep.Load.BytesDownloaded
		rt.Load.ConcurrencyActual = rep.Load.ConcurrencyActual
		rt.Load.ConcurrencyTarget = rep.Load.ConcurrencyTarget
		rt.Actual = rep.Load.ConcurrencyActual
	}
	if rep.Bandwidth != nil {
		rt.Bandwidth.UploadBps = rep.Bandwidth.UploadBps
		rt.Bandwidth.DownloadBps = rep.Bandwidth.DownloadBps
		rt.Bandwidth.NICRxBps = rep.Bandwidth.NICRxBps
		rt.Bandwidth.NICTxBps = rep.Bandwidth.NICTxBps
	}
	if rep.Local != nil {
		rt.LocalCap = rep.Local.LocalCap
		rt.LimitReason = rep.Local.LimitReason
	}
}

// SetLatency 更新 slave 的累计分位数快照。
func (r *Registry) SetLatency(slaveID string, snap metrics.LatencySnapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rt, ok := r.slaves[slaveID]
	if !ok {
		return
	}
	rt.Latency.Count = snap.Count
	rt.Latency.P50 = snap.P50
	rt.Latency.P95 = snap.P95
	rt.Latency.P99 = snap.P99
	rt.Latency.P999 = snap.P999
	rt.Latency.Max = snap.Max
}

// SetQuota 记录本轮分配给 slave 的配额。
func (r *Registry) SetQuota(slaveID string, quota int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rt, ok := r.slaves[slaveID]; ok {
		rt.Quota = quota
		rt.Target = quota
	}
}

// SetCmdVersion 记录已下发给 slave 的指令版本。
func (r *Registry) SetCmdVersion(slaveID string, version uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rt, ok := r.slaves[slaveID]; ok {
		rt.CmdVersion = version
	}
}

// OnlineSlaves 返回在线且 trusted 的 slave。
func (r *Registry) OnlineSlaves() []SlaveRuntime {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []SlaveRuntime
	for _, rt := range r.slaves {
		if rt.Online && rt.State == string(protocol.SlaveStateTrusted) {
			out = append(out, *rt)
		}
	}
	return out
}

// Describe 返回注册表的可读描述（用于日志）。
func (r *Registry) Describe() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return fmt.Sprintf("slave 总数 %d", len(r.slaves))
}
