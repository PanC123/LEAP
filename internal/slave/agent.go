package slave

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PanC123/LEAP/internal/filepool"
	"github.com/PanC123/LEAP/internal/limiter"
	"github.com/PanC123/LEAP/internal/metrics/proc"
	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/scenario"
)

// Agent 的运行参数常量。
const (
	// defaultReportInterval 是默认上报间隔（心跳与指标合并为一拍）。
	defaultReportInterval = time.Second
	// pollWaitSecs 是长轮询的服务端挂起秒数。
	pollWaitSecs = 25
	// pollTimeout 是长轮询请求的客户端超时（需大于挂起时间）。
	pollTimeout = 40 * time.Second
	// reconnectMinDelay 是首次重连的等待时间。
	reconnectMinDelay = time.Second
	// reconnectMaxDelay 是重连等待的上限。
	reconnectMaxDelay = 30 * time.Second
	// backoffJitterRatio 是重连抖动的比例（±20%）。
	backoffJitterRatio = 0.2
	// stopAckTimeout 是等待槽位收尾的上限。
	stopAckTimeout = 30 * time.Second
)

// 错误哨兵。
var (
	// errRevoked 表示 slave 已被吊销（不再重试）。
	errRevoked = errors.New("slave 已被吊销")
	// errInvalidToken 表示 token 无效（master 不认识这个 slave）。
	//
	// 与「被吊销」区分开：token 无效时 slave 应退回引导码重新接入，而不是退出。
	errInvalidToken = errors.New("token 无效")
)

// AgentConfig 是 Agent 的构造参数。
type AgentConfig struct {
	DataDir        string
	Connection     string
	Role           string
	ReportInterval time.Duration
	LogLevel       string
	// Disk 是要监控的块设备名（如 sda、dm-35、/dev/mapper/<vg>-<lv>）；空 = 汇总全部物理整盘。
	Disk string
	// NIC 是要监控的网卡名（如 eth0、bond0）；空 = 统计全部非 lo 网卡。
	NIC string
	// Version 是二进制版本，用于注册与页面展示。
	Version string
}

// Agent 是 slave 侧的连接与上报循环。
type Agent struct {
	cfg       AgentConfig
	spec      ConnectionSpec
	statePath string
	local     LocalState
	logger    *slog.Logger

	client     *http.Client
	pollClient *http.Client

	counters *Counters
	tracker  *limiter.BandwidthTracker
	sampler  *Sampler

	executorMu sync.Mutex
	exec       *Executor

	seq    uint64
	cmdAck uint64
	// idMu 只保护 slaveID / state：注册协程写、上报与轮询协程读。
	idMu           sync.RWMutex
	slaveID        string
	state          string
	phase          string
	reportInterval atomic.Int64
	// refusal 保存最近一次「拒绝执行指令」的原因（monitor 角色会用到）。
	refusal atomic.Value
	// finishedAcked 标记「任务完成确认」是否已回传（避免重复回传）。
	finishedAcked atomic.Bool
	// cleanupResult 是最近一次本地文件清理结果，随上报带回 master。
	cleanupResult atomic.Pointer[protocol.CleanupResult]

	needFiles atomic.Bool
}

// NewAgent 创建 Agent。
func NewAgent(cfg AgentConfig) (*Agent, error) {
	if cfg.DataDir == "" {
		return nil, errors.New("必须指定 --data-dir")
	}
	if cfg.Connection == "" {
		return nil, errors.New("必须指定 --connect")
	}
	spec, err := ParseConnection(cfg.Connection)
	if err != nil {
		return nil, err
	}
	if cfg.Role == "" {
		cfg.Role = string(protocol.SlaveRoleWorker)
	}
	if cfg.ReportInterval <= 0 {
		cfg.ReportInterval = defaultReportInterval
	}

	a := &Agent{
		cfg:        cfg,
		spec:       spec,
		statePath:  LocalStatePath(cfg.DataDir),
		logger:     slog.Default(),
		client:     &http.Client{Timeout: 30 * time.Second},
		pollClient: &http.Client{Timeout: pollTimeout},
		counters:   NewCounters(),
		tracker:    limiter.NewBandwidthTracker(0),
		phase:      "idle",
	}

	// 优先使用本地持久化的专属 token；没有则用连接串里的引导码。
	local, err := LoadLocalState(a.statePath)
	if err != nil && !errors.Is(err, ErrNoLocalState) {
		return nil, err
	}
	a.local = local

	collector, err := proc.NewCollectorWithDevices(cfg.Disk, cfg.NIC)
	if err != nil {
		return nil, fmt.Errorf("创建 /proc 采集器失败: %w", err)
	}
	if cfg.Disk != "" || cfg.NIC != "" {
		a.logger.Info("仅监控指定设备", "disk", cfg.Disk, "nic", cfg.NIC)
	}
	if cfg.Role == string(protocol.SlaveRoleMonitor) {
		if enabler, ok := collector.(interface{ EnableFlows() }); ok {
			enabler.EnableFlows()
		}
	}
	a.sampler = NewSampler(collector, a.counters, a.tracker)
	a.reportInterval.Store(int64(cfg.ReportInterval))
	return a, nil
}

// SlaveID 返回 slave 身份（注册后才有值）。
func (a *Agent) SlaveID() string {
	a.idMu.RLock()
	defer a.idMu.RUnlock()
	return a.slaveID
}

// State 返回当前身份状态（pending/trusted/revoked）。
func (a *Agent) State() string {
	a.idMu.RLock()
	defer a.idMu.RUnlock()
	return a.state
}

// setIdentity 更新身份与状态（注册协程调用）。
func (a *Agent) setIdentity(id, state string) {
	a.idMu.Lock()
	defer a.idMu.Unlock()
	a.slaveID = id
	a.state = state
}

// setState 更新状态。
func (a *Agent) setState(state string) {
	a.idMu.Lock()
	defer a.idMu.Unlock()
	a.state = state
}

// Run 注册 → 上报循环 + 轮询循环 → 断线重连。
func (a *Agent) Run(ctx context.Context) error {
	backoff := reconnectMinDelay
	for {
		err := a.session(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errRevoked) {
			a.logger.Error("slave 已被吊销，退出", "slave_id", a.SlaveID())
			return err
		}
		wait := jitter(backoff)
		a.logger.Warn("与 master 的会话中断，准备重连",
			"slave_id", a.SlaveID(), "err", err, "backoff", wait)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		backoff = nextBackoff(backoff)
	}
}

// session 建立一次会话：注册 → 并行跑上报循环与轮询循环。
func (a *Agent) session(ctx context.Context) error {
	if err := a.register(ctx); err != nil {
		return err
	}

	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	errCh := make(chan error, 2)
	go func() { errCh <- a.reportLoop(sessionCtx) }()
	go func() { errCh <- a.pollLoop(sessionCtx) }()

	err := <-errCh
	cancel()
	<-errCh // 等另一个循环退出，避免 goroutine 泄漏。
	return err
}

// register 向 master 登记身份。
//
// 重连策略（slave 机器重启是运维常态）：
//  1. 优先用本地持久化的**专属 token** 重连 —— master 未重建时走这条，slave_id 不变；
//  2. 专属 token 失效（master 重建/清库导致不认识该 token）→ 退回**引导码**重新注册，
//     此时 master 会分配**新的 slave_id**（旧记录已随 master 消失，属于预期）。
//
// 日志会明确区分这两条路径，便于用户判断「重启后是否需要重新接入 / 是否需要重新信任」。
func (a *Agent) register(ctx context.Context) error {
	req := a.registerRequest()

	// ① 专属 token 重连
	if a.local.Token != "" {
		var resp protocol.RegisterResponse
		err := a.postJSONWithToken(ctx, a.url("/slaves/register"), a.local.Token, req, &resp)
		if err == nil {
			return a.applyRegisterResponse(resp, false)
		}
		if !errors.Is(err, errInvalidToken) {
			return err
		}
		a.logger.Warn("专属 token 已失效（master 可能已重建或清库），改用引导码重新接入",
			"slave_id", a.local.SlaveID, "addr", a.spec.String())
		a.local.Token = ""
		a.local.SlaveID = ""
		if err := SaveLocalState(a.statePath, a.local); err != nil {
			return err
		}
	}

	// ② 引导码接入
	bootstrap := a.bootstrapToken()
	if bootstrap == "" {
		return errors.New("缺少引导码：无法接入 master（请用 afb://<引导码>@host:port 启动）")
	}
	var resp protocol.RegisterResponse
	if err := a.postJSONWithToken(ctx, a.url("/slaves/register"), bootstrap, req, &resp); err != nil {
		if errors.Is(err, errInvalidToken) {
			return fmt.Errorf("%w：引导码无效或已被轮换，请用新的引导码重新启动 slave: %v", errInvalidToken, err)
		}
		return err
	}
	return a.applyRegisterResponse(resp, true)
}

// registerRequest 构造注册请求。
func (a *Agent) registerRequest() protocol.RegisterRequest {
	cores, memTotal := a.systemInfo()
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "unknown"
	}
	return protocol.RegisterRequest{
		Hostname:      hostname,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		CPUCores:      cores,
		MemTotalBytes: memTotal,
		AgentVersion:  a.version(),
		Role:          a.cfg.Role,
	}
}

// applyRegisterResponse 处理注册应答并持久化本地状态。
func (a *Agent) applyRegisterResponse(resp protocol.RegisterResponse, viaBootstrap bool) error {
	a.setIdentity(resp.SlaveID, resp.State)
	if resp.State == string(protocol.SlaveStateRevoked) {
		return errRevoked
	}
	if resp.Token != "" {
		// 首次接入（或用引导码重新接入）：持久化专属 token 与引导码（0600）。
		a.local.SlaveID = resp.SlaveID
		a.local.Token = resp.Token
		a.local.Bootstrap = a.bootstrapToken()
		a.local.MasterURL = a.spec.BaseURL()
		a.local.Role = a.cfg.Role
		a.local.Version = protocol.Version
		if err := SaveLocalState(a.statePath, a.local); err != nil {
			return err
		}
	}
	if viaBootstrap {
		a.logger.Info("已用引导码接入 master（分配新的 slave_id；若 master 开启了人工信任，请重新信任）",
			"slave_id", a.SlaveID(), "state", a.State(), "addr", a.spec.String())
	} else {
		a.logger.Info("已用专属 token 重连 master",
			"slave_id", a.SlaveID(), "state", a.State(), "addr", a.spec.String())
	}
	return nil
}

// bootstrapToken 返回可用于重新接入的引导码。
//
// 优先用本地持久化的引导码（连接串里的 token 也可能是专属 token），
// 其次回退到连接串里的 token。
func (a *Agent) bootstrapToken() string {
	if a.local.Bootstrap != "" {
		return a.local.Bootstrap
	}
	return a.spec.Token
}

// reportLoop 周期上报。
//
// 间隔可由 master 通过指令调整（SlaveSettings.ReportIntervalMs），故每轮重新读取。
func (a *Agent) reportLoop(ctx context.Context) error {
	for {
		interval := time.Duration(a.reportInterval.Load())
		if interval <= 0 {
			interval = defaultReportInterval
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if err := a.report(ctx); err != nil {
			if errors.Is(err, errRevoked) {
				return err
			}
			a.logger.Warn("上报失败", "slave_id", a.SlaveID(), "err", err)
		}
		a.maybeFinishTask(ctx)
	}
}

// maybeFinishTask 在**有限任务**（基线）跑完后自动回传 stop/ack，
// 让 master 收敛任务状态（否则任务会一直停在 running，直到人工点停止）。
func (a *Agent) maybeFinishTask(ctx context.Context) {
	a.executorMu.Lock()
	exec := a.exec
	a.executorMu.Unlock()
	if exec == nil || !exec.Finished() {
		return
	}
	if a.finishedAcked.Swap(true) {
		return
	}
	taskID := exec.TaskID()
	if taskID == "" {
		a.finishedAcked.Store(false)
		return
	}
	a.setPhase("done")
	final := a.buildReport()
	ack := protocol.StopAckRequest{
		Version: atomic.LoadUint64(&a.cmdAck),
		TaskID:  taskID,
		Final:   &final,
		Aborted: false,
	}
	var resp protocol.StopAckResponse
	if err := a.postJSON(ctx, a.url("/slaves/"+a.SlaveID()+"/stop/ack"), ack, &resp); err != nil {
		// 回传失败则下拍重试。
		a.finishedAcked.Store(false)
		a.logger.Warn("回传任务完成确认失败", "task_id", taskID, "err", err)
		return
	}
	a.logger.Info("任务已跑完并上报完成确认", "task_id", taskID)
}

// applySettings 应用 slave 本地设置（上报间隔、带宽上限、磁盘水位）。
//
// 任何指令类型都会调用：这样 master 改设置后能立即生效，
// 而不必等到下一个任务启动（那会让「调整上报心跳」看起来完全没反应）。
// runScript 异步执行 master 下发的 shell 脚本；不收集状态，只记录输出摘要。
func (a *Agent) runScript(script string) {
	if script == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
		out, err := cmd.CombinedOutput()
		if err != nil {
			a.logger.Warn("脚本执行失败", "err", err, "output", truncateOutput(string(out), 4096))
			return
		}
		a.logger.Info("脚本执行完成", "output", truncateOutput(string(out), 4096))
	}()
}

// cleanupFiles 删除本地文件池中早于 beforeUnix 的压测文件。
//
// 执行是同步的：master 的长轮询会等它返回；结果写入 cleanupResult，
// 由下一次 report 带给 master（不另开上报通道）。
func (a *Agent) cleanupFiles(cleanupID string, beforeUnix int64) {
	start := time.Now()
	result := protocol.CleanupResult{
		CleanupID:  cleanupID,
		BeforeUnix: beforeUnix,
		At:         start.UTC(),
	}
	if beforeUnix <= 0 {
		result.Error = "清理截止时间非法"
		a.cleanupResult.Store(&result)
		a.logger.Warn("本地文件清理失败", "err", result.Error)
		return
	}
	files, bytes, err := filepool.CleanupOlderThan(a.benchRoot(), time.Unix(beforeUnix, 0))
	result.FilesRemoved = int64(files)
	result.BytesFreed = bytes
	if err != nil {
		result.Error = err.Error()
		a.logger.Warn("本地文件清理失败", "err", err, "before", beforeUnix)
	} else {
		a.logger.Info("本地文件清理完成", "cleanup_id", cleanupID,
			"files_removed", files, "bytes_freed", bytes, "elapsed", time.Since(start))
	}
	a.cleanupResult.Store(&result)
}

func truncateOutput(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

func (a *Agent) applySettings(s protocol.SlaveSettings) {
	a.sampler.SetDiskWatermark(s.DiskWatermark)
	a.sampler.SetBandwidthLimit(s.BandwidthLimitBps)
	a.setReportInterval(s.ReportIntervalMs)
	a.counters.SetRecordRequests(s.RecordRequests)
}

// setReportInterval 更新上报间隔（master 指令可调）。
func (a *Agent) setReportInterval(ms int) {
	if ms <= 0 {
		return
	}
	a.reportInterval.Store(int64(time.Duration(ms) * time.Millisecond))
}

// report 上报一拍数据。
func (a *Agent) report(ctx context.Context) error {
	rep := a.buildReport()
	var resp protocol.ReportResponse
	if err := a.postJSON(ctx, a.url("/slaves/"+a.SlaveID()+"/report"), rep, &resp); err != nil {
		// 失败时把本拍请求明细放回缓冲区，避免网络抖动丢数据。
		a.counters.RestoreRequests(rep.Requests)
		return err
	}
	a.counters.ClearRequests()
	a.setState(resp.State)
	if resp.State == string(protocol.SlaveStateRevoked) {
		return errRevoked
	}
	return nil
}

// buildReport 组装一拍上报内容。
func (a *Agent) buildReport() protocol.ReportRequest {
	now := time.Now().UTC()
	actual, target, _ := a.executorStats()
	res := a.sampler.Sample(now, actual)
	a.counters.SetConcurrency(actual, target)

	rep := protocol.ReportRequest{
		SlaveID:   a.SlaveID(),
		Seq:       atomic.AddUint64(&a.seq, 1),
		Timestamp: now,
		Role:      a.cfg.Role,
		CmdAck:    atomic.LoadUint64(&a.cmdAck),
		OS:        &res.OS,
	}
	if cleanup := a.cleanupResult.Load(); cleanup != nil {
		value := *cleanup
		rep.Cleanup = &value
	}

	if a.isMonitor() {
		// monitor：只上报 OS 指标，不带任何压测相关字段。
		rep.Phase = "idle"
		if reason, ok := a.refusal.Load().(string); ok && reason != "" {
			rep.Error = reason
		}
		return rep
	}

	local := res.Local
	if cap, reason := a.executorLocalCap(); cap > 0 {
		local.LocalCap = cap
		local.LimitReason = reason
	}
	local.FilesPlanned = a.filesPlanned()

	rep.TaskID = a.currentTaskID()
	rep.Phase = a.currentPhase()
	rep.Load = &res.Load
	rep.Bandwidth = &res.Bandwidth
	rep.Latency = res.Latency
	rep.RedirectLatency = res.RedirectLatency
	rep.Local = &local
	rep.Destinations = a.counters.Destinations()
	rep.Requests = a.counters.Requests()
	if a.needFiles.Swap(false) {
		rep.Files = a.fileInfos()
	}
	return rep
}

// pollLoop 长轮询拉指令。
func (a *Agent) pollLoop(ctx context.Context) error {
	var lastVersion uint64
	for {
		req := protocol.PollRequest{LastVersion: lastVersion, WaitSecs: pollWaitSecs}
		var resp protocol.PollResponse
		if err := a.postPoll(ctx, a.url("/slaves/"+a.SlaveID()+"/task/poll"), req, &resp); err != nil {
			return err
		}
		if resp.State == string(protocol.SlaveStateRevoked) {
			return errRevoked
		}
		if resp.Command != nil {
			if err := a.handleCommand(ctx, resp.Command); err != nil {
				if errors.Is(err, errRevoked) {
					return err
				}
				a.logger.Error("执行指令失败", "cmd_type", resp.Command.Type, "err", err)
			}
			lastVersion = resp.Command.Version
		}
	}
}

// isMonitor 返回本节点是否为监控角色（只采集 OS 指标，不参与压测）。
func (a *Agent) isMonitor() bool {
	return a.cfg.Role == string(protocol.SlaveRoleMonitor)
}

// handleCommand 执行一条指令。
func (a *Agent) handleCommand(ctx context.Context, cmd *protocol.Command) error {
	// 协议约定：slave 只接受比 CmdAck 大的版本（架构 §2.1）。
	// 重复投递（例如 ack 丢失后 master 重发）必须忽略，否则会重复启动任务。
	if acked := atomic.LoadUint64(&a.cmdAck); cmd.Version <= acked {
		a.logger.Info("忽略重复指令", "cmd_type", cmd.Type, "cmd_version", cmd.Version, "cmd_ack", acked)
		return nil
	}
	atomic.StoreUint64(&a.cmdAck, cmd.Version)
	a.logger.Info("收到指令", "cmd_type", cmd.Type, "cmd_version", cmd.Version, "target", cmd.Target)

	// monitor 角色只观测不压测：明确拒绝压测类指令（master 正常不会下发，这里是兜底）。
	if a.isMonitor() && (cmd.Type == protocol.CommandStart || cmd.Type == protocol.CommandTarget) {
		reason := "monitor 角色不执行压测任务"
		a.refusal.Store(reason)
		a.logger.Warn("已拒绝指令", "cmd_type", cmd.Type, "cmd_version", cmd.Version, "reason", reason)
		a.setPhase("idle")
		return nil
	}

	switch cmd.Type {
	case protocol.CommandStart:
		return a.startTask(ctx, cmd)
	case protocol.CommandTarget:
		a.executorMu.Lock()
		exec := a.exec
		a.executorMu.Unlock()
		if exec != nil {
			exec.Adjust(cmd.Target, cmd.RampSecs)
		}
		a.setPhase(cmd.Scenario.Kind)
	case protocol.CommandSettings:
		// 仅更新本地设置，不影响正在运行的任务。
		a.applySettings(cmd.Settings)
	case protocol.CommandScript:
		a.runScript(cmd.Script)
		return nil
	case protocol.CommandCleanup:
		a.cleanupFiles(cmd.CleanupID, cmd.BeforeUnix)
		return nil
	case protocol.CommandStop:
		return a.stopTask(ctx, cmd, false)
	case protocol.CommandAbort:
		return a.stopTask(ctx, cmd, true)
	default:
		return fmt.Errorf("未知指令类型: %q", cmd.Type)
	}
	return nil
}

// startTask 按 start 指令启动任务。
func (a *Agent) startTask(ctx context.Context, cmd *protocol.Command) error {
	// 任务开始前重置计数与延迟直方图：
	// 压测任务的指标必须是**该任务内**的量（否则跨任务累加，报告不可信）。
	// 放在最前面：即使后续步骤失败，本任务的计数也是干净的（0 次尝试）。
	if !a.isMonitor() {
		a.counters.Reset()
	}

	spec := scenario.Spec{
		Kind:               scenario.Kind(cmd.Scenario.Kind),
		BaseURL:            cmd.Scenario.BaseURL,
		RepoPath:           cmd.Scenario.RepoPath,
		FileSize:           cmd.Scenario.FileSize,
		FileCount:          cmd.Scenario.FileCount,
		UploadPercent:      cmd.Scenario.UploadPercent,
		UniqueUpload:       cmd.Scenario.UniqueUpload,
		UniqueUploadPath:   cmd.Scenario.UniqueUploadPath,
		ProbeMethod:        cmd.Scenario.ProbeMethod,
		ProbeHeaders:       cmd.Scenario.ProbeHeaders,
		ProbeBody:          cmd.Scenario.ProbeBody,
		ProbeBodyType:      cmd.Scenario.ProbeBodyType,
		BaselineTargets:    convertBaselineTargets(cmd.Scenario.BaselineTargets),
		BaselineIterations: cmd.Scenario.BaselineIterations,
		MavenRequests:      convertMavenRequests(cmd.Scenario.MavenRequests),
	}
	if cred := cmd.Scenario.Credential; cred != nil {
		spec.Credential = &scenario.Credential{
			Kind:     cred.Kind,
			Username: cred.Username,
			Secret:   cred.Secret,
		}
	}
	plan, err := scenario.Build(spec)
	if err != nil {
		return fmt.Errorf("构造执行计划失败: %w", err)
	}

	// 文件池：基线场景也需要（要上传一个文件），固定 1 个文件；拨测不需要。
	fileCount := spec.FileCount
	if spec.Kind == scenario.KindBaseline && fileCount < 1 {
		fileCount = 1
	}
	var pool *filepool.Pool
	if fileCount > 0 && spec.FileSize > 0 && spec.Kind != scenario.KindHTTPProbe && !spec.UniqueUpload {
		pool, err = filepool.Open(a.benchRoot(), cmd.TaskID, a.SlaveID(), spec.FileSize, fileCount)
		if err != nil {
			return fmt.Errorf("打开文件池失败: %w", err)
		}
	}
	a.sampler.SetPool(pool)
	a.applySettings(cmd.Settings)

	// 新任务开始前，停掉上一个任务的执行器：
	// 否则旧任务的槽位会继续发请求（压测流量叠加、带宽被白白占用）。
	a.executorMu.Lock()
	previous := a.exec
	a.executorMu.Unlock()
	if previous != nil {
		previous.Abort()
		// 等旧槽位退出（带上限，避免极端情况下卡住）。
		waitCtx, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = previous.Wait(waitCtx)
		waitCancel()
	}

	exec := NewExecutor(ExecutorConfig{
		TaskID:         cmd.TaskID,
		SlaveID:        a.SlaveID(),
		Counters:       a.counters,
		Tracker:        a.tracker,
		Pool:           pool,
		Credential:     spec.Credential,
		Watermark:      cmd.Settings.DiskWatermark,
		RequestTimeout: defaultRequestTimeout,
		MaxConcurrency: cmd.Target,
	})
	a.executorMu.Lock()
	a.exec = exec
	a.executorMu.Unlock()
	a.finishedAcked.Store(false)

	// 执行器必须使用**独立于长轮询会话**的 context：
	// master 重启 / 网络抖动会断开 pollLoop 并取消 session ctx，但压测任务
	// 应当继续跑（共识：master 重启 slave 继续执行，重连后恢复上报）。
	// 若直接传 session ctx，master 一重启所有槽位就会退出，任务变成
	// 「master 显示 running、slave 实际并发 0」的僵尸状态。
	// WithoutCancel 保留 ctx 中的值（如重定向 recorder），但不继承取消信号；
	// 停止仍由 executor.Abort/Stop 自己的 cancel 控制。
	if err := exec.Start(context.WithoutCancel(ctx), plan); err != nil {
		return fmt.Errorf("启动执行器失败: %w", err)
	}
	exec.Adjust(cmd.Target, cmd.RampSecs)
	a.setPhase(string(spec.Kind))
	a.needFiles.Store(true)
	a.logger.Info("任务已启动",
		"task_id", cmd.TaskID, "kind", string(spec.Kind), "target", cmd.Target,
		"files", fileCount, "file_size", spec.FileSize, "has_pool", pool != nil)
	return nil
}

// stopTask 处理停止指令：停止执行 → 等待收尾 → 回 stop/ack。
func (a *Agent) stopTask(ctx context.Context, cmd *protocol.Command, aborted bool) error {
	a.executorMu.Lock()
	exec := a.exec
	a.executorMu.Unlock()

	a.setPhase("stopping")
	if exec != nil {
		if aborted {
			exec.Abort()
		} else {
			exec.Stop()
		}
		waitCtx, cancel := context.WithTimeout(ctx, stopAckTimeout)
		defer cancel()
		if err := exec.Wait(waitCtx); err != nil {
			a.logger.Warn("等待槽位收尾超时", "slave_id", a.SlaveID(), "err", err)
		}
	}

	final := a.buildReport()
	ack := protocol.StopAckRequest{
		Version: cmd.Version,
		TaskID:  cmd.TaskID,
		Final:   &final,
		Aborted: aborted,
	}
	var resp protocol.StopAckResponse
	if err := a.postJSON(ctx, a.url("/slaves/"+a.SlaveID()+"/stop/ack"), ack, &resp); err != nil {
		return err
	}
	a.setPhase("done")
	return nil
}

// convertMavenRequests 把协议层的 Maven 请求转换为场景层的类型。
func convertMavenRequests(in []protocol.MavenRequest) []scenario.MavenRequest {
	if len(in) == 0 {
		return nil
	}
	out := make([]scenario.MavenRequest, 0, len(in))
	for _, r := range in {
		out = append(out, scenario.MavenRequest{Method: r.Method, URL: r.URL, Headers: r.Headers})
	}
	return out
}

// convertBaselineTargets 把协议层的基线目标转换为场景层的类型。
func convertBaselineTargets(in []protocol.BaselineTarget) []scenario.BaselineTarget {
	if len(in) == 0 {
		return nil
	}
	out := make([]scenario.BaselineTarget, 0, len(in))
	for _, t := range in {
		target := scenario.BaselineTarget{
			Name:   t.Name,
			URL:    t.URL,
			Repo:   t.Repo,
			Header: t.Header,
		}
		if t.Credential != nil {
			target.Credential = &scenario.Credential{
				Kind:     t.Credential.Kind,
				Username: t.Credential.Username,
				Secret:   t.Credential.Secret,
			}
		}
		out = append(out, target)
	}
	return out
}

// benchRoot 返回文件池根目录。
func (a *Agent) benchRoot() string {
	return a.cfg.DataDir + "/bench"
}

// executorStats 返回执行器的实际并发、目标并发与受限原因。
func (a *Agent) executorStats() (int, int, string) {
	a.executorMu.Lock()
	exec := a.exec
	a.executorMu.Unlock()
	if exec == nil {
		return 0, 0, limiter.ReasonNone
	}
	return exec.Stats()
}

// executorLocalCap 返回执行器算出的本地上限与受限原因。
func (a *Agent) executorLocalCap() (int, string) {
	a.executorMu.Lock()
	exec := a.exec
	a.executorMu.Unlock()
	if exec == nil {
		return 0, limiter.ReasonNone
	}
	return exec.LocalCap()
}

// currentTaskID 返回当前任务 ID。
func (a *Agent) currentTaskID() string {
	a.executorMu.Lock()
	defer a.executorMu.Unlock()
	if a.exec == nil {
		return ""
	}
	return a.exec.taskID
}

// currentPhase 返回当前阶段标识。
func (a *Agent) currentPhase() string {
	a.executorMu.Lock()
	defer a.executorMu.Unlock()
	return a.phase
}

// setPhase 设置阶段标识。
func (a *Agent) setPhase(phase string) {
	a.executorMu.Lock()
	defer a.executorMu.Unlock()
	switch scenario.Kind(phase) {
	case scenario.KindGenericUpload:
		a.phase = "upload"
	case scenario.KindGenericDownload:
		a.phase = "download"
	case scenario.KindGenericMixed:
		a.phase = "mixed"
	case scenario.KindHTTPProbe:
		a.phase = "upload"
	case scenario.KindBaseline:
		a.phase = "baseline"
	default:
		a.phase = phase
	}
}

// filesPlanned 返回当前任务计划的文件数。
func (a *Agent) filesPlanned() int {
	a.executorMu.Lock()
	exec := a.exec
	a.executorMu.Unlock()
	if exec == nil {
		return 0
	}
	exec.mu.Lock()
	defer exec.mu.Unlock()
	if exec.pool == nil {
		return 0
	}
	return exec.pool.TargetCount()
}

// fileInfos 返回文件池清单（重连后首次上报 / 任务启动时全量带）。
func (a *Agent) fileInfos() []protocol.FileInfo {
	a.executorMu.Lock()
	exec := a.exec
	a.executorMu.Unlock()
	if exec == nil {
		return nil
	}
	exec.mu.Lock()
	pool := exec.pool
	exec.mu.Unlock()
	if pool == nil {
		return nil
	}
	files := pool.Files()
	out := make([]protocol.FileInfo, 0, len(files))
	for _, f := range files {
		out = append(out, protocol.FileInfo{
			Index:    f.Index,
			Name:     fmt.Sprintf("%d.data", f.Index),
			Size:     f.Size,
			Uploaded: f.Uploaded,
		})
	}
	return out
}

// url 拼出 master 侧的完整 URL。
func (a *Agent) url(path string) string {
	return a.spec.BaseURL() + protocol.APIPrefix + path
}

// token 返回当前使用的凭据（专属 token 优先，否则用引导码）。
func (a *Agent) token() string {
	if a.local.Token != "" {
		return a.local.Token
	}
	return a.spec.Token
}

// postJSON 发送 JSON 请求并解析 JSON 响应（使用当前 token）。
func (a *Agent) postJSON(ctx context.Context, url string, in any, out any) error {
	return a.doJSON(ctx, a.client, a.token(), url, in, out)
}

// postJSONWithToken 用指定 token 发送 JSON 请求（注册时按凭据分别尝试）。
func (a *Agent) postJSONWithToken(ctx context.Context, url, token string, in any, out any) error {
	return a.doJSON(ctx, a.client, token, url, in, out)
}

// postPoll 发送长轮询请求。
func (a *Agent) postPoll(ctx context.Context, url string, in any, out any) error {
	return a.doJSON(ctx, a.pollClient, a.token(), url, in, out)
}

// doJSON 是 postJSON / postPoll 的公共实现。
func (a *Agent) doJSON(ctx context.Context, client *http.Client, token, url string, in any, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("序列化请求失败: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("请求 %s 失败: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return decodeError(resp)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("解析响应失败: %w", err)
	}
	return nil
}

// decodeError 把 master 的错误响应转换为 Go 错误。
func decodeError(resp *http.Response) error {
	var body protocol.ErrorBody
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Error.Code == "" {
		return fmt.Errorf("master 返回 HTTP %d", resp.StatusCode)
	}
	switch body.Error.Code {
	case protocol.ErrRevoked:
		return errRevoked
	case protocol.ErrInvalidToken:
		return fmt.Errorf("%w: %s", errInvalidToken, body.Error.Message)
	default:
		return fmt.Errorf("master 返回错误 %s: %s", body.Error.Code, body.Error.Message)
	}
}

// systemInfo 返回 CPU 核数与内存总量。
func (a *Agent) systemInfo() (int, uint64) {
	cores := runtime.NumCPU()
	var memTotal uint64
	if collector, err := proc.NewCollector(); err == nil {
		if sample, err := collector.Collect(); err == nil {
			memTotal = sample.MemTotalBytes
		}
	}
	return cores, memTotal
}

// version 返回 agent 版本号。
func (a *Agent) version() string {
	if a.cfg.Version != "" {
		return a.cfg.Version
	}
	if a.local.Version > 0 {
		return fmt.Sprintf("v%d", a.local.Version)
	}
	return "dev"
}

// nextBackoff 返回下一次重连的等待时间（指数退避，上限 30s）。
func nextBackoff(current time.Duration) time.Duration {
	next := current * 2
	if next > reconnectMaxDelay {
		next = reconnectMaxDelay
	}
	return next
}

// jitter 给等待时间加 ±20% 的随机抖动。
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	delta := float64(d) * backoffJitterRatio
	offset := (rand.Float64()*2 - 1) * delta
	return time.Duration(float64(d) + offset)
}
