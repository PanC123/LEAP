package master

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/scenario"
	"github.com/PanC123/LEAP/internal/scheduler"
	"github.com/PanC123/LEAP/internal/storage"
)

// 任务状态。
const (
	TaskStatusDraft    = "draft"
	TaskStatusRunning  = "running"
	TaskStatusStopping = "stopping"
	TaskStatusStopped  = "stopped"
	TaskStatusFailed   = "failed"
)

// DefaultStopTimeout 是优雅停止的等待上限（30s）。
const DefaultStopTimeout = 30 * time.Second

// DefaultBandwidthBps 是全局缺省标称带宽（bit/s，1Gbps）。
//
// 共识 §7.11：带宽限流阈值是「用户配置的标称带宽」的 80%；
// slave 侧的限流按该值的 80% 触发（见 internal/limiter 的迟滞带）。
const DefaultBandwidthBps uint64 = 1_000_000_000

// DefaultDiskWatermark 是全局缺省磁盘水位。
const DefaultDiskWatermark = 0.90

// bitsPerByte 是字节与比特换算系数（速率统一用 bit/s）。
const bitsPerByte = 8

// 错误哨兵。
var (
	// ErrTaskNotFound 表示任务不存在。
	ErrTaskNotFound = errors.New("任务不存在")
	// ErrTaskState 表示任务状态不允许该操作。
	ErrTaskState = errors.New("任务状态不允许该操作")
)

// TaskSpec 是创建任务的参数。
type TaskSpec struct {
	Name               string
	Kind               string
	TargetID           string
	Scenario           protocol.ScenarioSpec
	CredentialID       string
	TargetConcurrency  int
	RampSeconds        int
	FileSize           int64
	FileCount          int
	UploadPercent      int
	UniqueUpload       bool
	UniqueUploadPath   bool
	BaselineTargets    []protocol.BaselineTarget
	BaselineIterations int
}

// TaskState 是任务的运行时状态。
type TaskState struct {
	ID           string
	Kind         string
	Status       string // draft|running|stopping|stopped|failed
	Target       int
	RampSecs     int
	Slaves       map[string]*TaskSlaveState
	StartedAt    time.Time
	EndedAt      time.Time
	StopDeadline time.Time
	Spec         TaskSpec
}

// TaskSlaveState 是任务中某个 slave 的状态。
type TaskSlaveState struct {
	SlaveID    string
	Weight     int
	Quota      int
	CmdVersion uint64
	CmdAck     uint64
	Confirmed  bool // 是否已回 stop/ack
	Final      *protocol.ReportRequest
}

// slaveSignal 是单个 slave 的指令唤醒信号。
type slaveSignal struct {
	mu sync.Mutex
	ch chan struct{}
}

// newSlaveSignal 创建唤醒信号。
func newSlaveSignal() *slaveSignal {
	return &slaveSignal{ch: make(chan struct{})}
}

// broadcast 唤醒所有等待者。
func (s *slaveSignal) broadcast() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.ch)
	s.ch = make(chan struct{})
}

// wait 等待唤醒信号或超时。
func (s *slaveSignal) wait(ctx context.Context, timeout time.Duration) {
	s.mu.Lock()
	ch := s.ch
	s.mu.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-ch:
	case <-timer.C:
	}
}

// TaskManager 管理任务生命周期。
type TaskManager struct {
	mu       sync.Mutex
	tasks    map[string]*TaskState
	commands map[string]*protocol.Command
	signals  map[string]*slaveSignal

	ctx      context.Context
	store    *storage.Store
	sched    *scheduler.Scheduler
	agg      *Aggregator
	registry *Registry
	events   *EventBus
	keyring  *storage.Keyring

	// timeoutMu 只保护停止超时相关字段（与 tm.mu 分开，避免锁序问题）。
	timeoutMu sync.RWMutex
	// stopTimeout 是缺省的优雅停止等待上限。
	stopTimeout time.Duration
	// stopTimeoutOverride 是显式设置的停止超时（测试/程序化调用优先于全局设置）。
	stopTimeoutOverride *time.Duration
}

// NewTaskManager 创建任务管理器。
func NewTaskManager(ctx context.Context, store *storage.Store, sched *scheduler.Scheduler,
	agg *Aggregator, registry *Registry, events *EventBus, keyring *storage.Keyring) *TaskManager {
	return &TaskManager{
		ctx:         ctx,
		tasks:       map[string]*TaskState{},
		commands:    map[string]*protocol.Command{},
		signals:     map[string]*slaveSignal{},
		store:       store,
		sched:       sched,
		agg:         agg,
		registry:    registry,
		events:      events,
		keyring:     keyring,
		stopTimeout: DefaultStopTimeout,
	}
}

// Create 创建任务（draft 状态）。
func (tm *TaskManager) Create(spec TaskSpec) (string, error) {
	id, err := newEntityID("tsk")
	if err != nil {
		return "", err
	}
	if spec.RampSeconds < 0 {
		spec.RampSeconds = 0
	}
	// 0 = 立即拉满（与 UI 文案一致）；不再默认成 30s。
	now := time.Now().UTC()

	// 场景快照不含凭据明文（只存 credential id）。
	scenarioSnapshot := spec.Scenario
	scenarioSnapshot.Credential = nil
	baselineJSON := marshalJSON(spec.BaselineTargets)

	row := storage.TaskRow{
		ID:       id,
		Name:     spec.Name,
		Kind:     spec.Kind,
		Status:   TaskStatusDraft,
		TargetID: spec.TargetID,
		ScenarioJSON: marshalJSON(map[string]any{
			"scenario":         scenarioSnapshot,
			"credential_id":    spec.CredentialID,
			"baseline_targets": spec.BaselineTargets,
		}),
		TargetConcurrency:   spec.TargetConcurrency,
		RampSeconds:         spec.RampSeconds,
		FileSize:            spec.FileSize,
		FileCount:           spec.FileCount,
		UploadPercent:       spec.UploadPercent,
		BaselineTargetsJSON: baselineJSON,
		BaselineIterations:  spec.BaselineIterations,
		CreatedAt:           now,
	}
	if err := tm.store.UpsertTask(row); err != nil {
		return "", err
	}

	tm.mu.Lock()
	tm.tasks[id] = &TaskState{
		ID:       id,
		Kind:     spec.Kind,
		Status:   TaskStatusDraft,
		Target:   spec.TargetConcurrency,
		RampSecs: spec.RampSeconds,
		Slaves:   map[string]*TaskSlaveState{},
		Spec:     spec,
	}
	tm.mu.Unlock()

	tm.publishTask(id)
	return id, nil
}

// Start 计算配额并下发 start 指令。
func (tm *TaskManager) Start(taskID string) error {
	tm.mu.Lock()
	task, ok := tm.tasks[taskID]
	if !ok {
		tm.mu.Unlock()
		return ErrTaskNotFound
	}
	if task.Status != TaskStatusDraft && task.Status != TaskStatusFailed {
		tm.mu.Unlock()
		return fmt.Errorf("%w: 任务当前状态为 %s", ErrTaskState, task.Status)
	}
	task.Status = TaskStatusRunning
	task.StartedAt = time.Now().UTC()
	tm.mu.Unlock()

	// 新任务从干净的延迟 histogram/采样缓冲开始，避免跨任务污染 p95。
	tm.agg.Reset()

	if err := tm.store.UpdateTaskStatus(taskID, TaskStatusRunning, &task.StartedAt, nil); err != nil {
		return err
	}
	tm.sched.SetTarget(task.Target)
	tm.dispatch(taskID, protocol.CommandStart)
	tm.publishTask(taskID)
	return nil
}

// SetConcurrency 调整目标并发（走过渡时长平滑调整）。
func (tm *TaskManager) SetConcurrency(taskID string, target int, rampSecs int) error {
	tm.mu.Lock()
	task, ok := tm.tasks[taskID]
	if !ok {
		tm.mu.Unlock()
		return ErrTaskNotFound
	}
	if task.Status != TaskStatusRunning {
		tm.mu.Unlock()
		return fmt.Errorf("%w: 任务当前状态为 %s", ErrTaskState, task.Status)
	}
	task.Target = target
	if rampSecs > 0 {
		task.RampSecs = rampSecs
	}
	tm.mu.Unlock()

	tm.sched.SetTarget(target)
	// 落库：调并发后 API/历史报告要能看到新的目标并发与过渡时长。
	if err := tm.store.UpdateTaskConcurrency(taskID, target, task.RampSecs); err != nil {
		return err
	}
	tm.dispatch(taskID, protocol.CommandTarget)
	tm.publishTask(taskID)
	return nil
}

// Stop 优雅停止：广播 stop 指令 + 30s 短超时。
func (tm *TaskManager) Stop(taskID string) error {
	tm.mu.Lock()
	task, ok := tm.tasks[taskID]
	if !ok {
		tm.mu.Unlock()
		return ErrTaskNotFound
	}
	if task.Status != TaskStatusRunning {
		tm.mu.Unlock()
		return fmt.Errorf("%w: 任务当前状态为 %s", ErrTaskState, task.Status)
	}
	timeout := tm.stopTimeoutDuration()
	task.Status = TaskStatusStopping
	deadline := time.Now().Add(timeout)
	task.StopDeadline = deadline
	tm.mu.Unlock()

	if err := tm.store.UpdateTaskStatus(taskID, TaskStatusStopping, nil, nil); err != nil {
		return err
	}
	tm.dispatch(taskID, protocol.CommandStop)
	tm.publishTask(taskID)

	// 30s 超时兜底：未确认的 slave 按「已确认收尾的部分」汇总。
	go tm.waitStopDeadline(taskID, deadline)
	return nil
}

// waitStopDeadline 等待停止截止时间，到期后强制汇总。
func (tm *TaskManager) waitStopDeadline(taskID string, deadline time.Time) {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-tm.ctx.Done():
		return
	case <-timer.C:
	}
	tm.mu.Lock()
	task, ok := tm.tasks[taskID]
	if !ok {
		tm.mu.Unlock()
		return
	}
	if task.Status != TaskStatusStopping {
		tm.mu.Unlock()
		return
	}
	tm.mu.Unlock()
	if err := tm.Finalize(taskID); err != nil {
		slog.Error("超时汇总任务失败", "task_id", taskID, "err", err)
	}
}

// Abort 强制停止（放弃在途请求）。
func (tm *TaskManager) Abort(taskID string) error {
	tm.mu.Lock()
	task, ok := tm.tasks[taskID]
	if !ok {
		tm.mu.Unlock()
		return ErrTaskNotFound
	}
	timeout := tm.stopTimeoutDuration()
	task.Status = TaskStatusStopping
	task.StopDeadline = time.Now().Add(timeout)
	tm.mu.Unlock()

	if err := tm.store.UpdateTaskStatus(taskID, TaskStatusStopping, nil, nil); err != nil {
		return err
	}
	tm.dispatch(taskID, protocol.CommandAbort)
	tm.publishTask(taskID)
	go tm.waitStopDeadline(taskID, time.Now().Add(timeout))
	return nil
}

// ConfirmStop 记录某个 slave 的 stop/ack。
func (tm *TaskManager) ConfirmStop(taskID, slaveID string, final *protocol.ReportRequest) error {
	tm.mu.Lock()
	task, ok := tm.tasks[taskID]
	if !ok {
		tm.mu.Unlock()
		return ErrTaskNotFound
	}
	state, ok := task.Slaves[slaveID]
	if !ok {
		state = &TaskSlaveState{SlaveID: slaveID}
		task.Slaves[slaveID] = state
	}
	state.Confirmed = true
	state.Final = final
	allConfirmed := true
	for _, st := range task.Slaves {
		if !st.Confirmed {
			allConfirmed = false
			break
		}
	}
	tm.mu.Unlock()

	if allConfirmed {
		return tm.Finalize(taskID)
	}
	tm.publishTask(taskID)
	return nil
}

// Finalize 汇总落库。
func (tm *TaskManager) Finalize(taskID string) error {
	tm.mu.Lock()
	task, ok := tm.tasks[taskID]
	if !ok {
		tm.mu.Unlock()
		return ErrTaskNotFound
	}
	if task.Status == TaskStatusStopped {
		tm.mu.Unlock()
		return nil
	}
	task.Status = TaskStatusStopped
	task.EndedAt = time.Now().UTC()
	summary := tm.computeSummaryLocked(task)
	tm.mu.Unlock()

	if err := tm.store.UpsertTaskSummary(summary); err != nil {
		return err
	}
	for _, row := range summary.Slaves {
		if err := tm.store.UpsertTaskSummarySlave(row); err != nil {
			return err
		}
	}
	if err := tm.store.UpdateTaskStatus(taskID, TaskStatusStopped, nil, &task.EndedAt); err != nil {
		return err
	}
	tm.publishTask(taskID)
	slog.Info("任务已汇总", "task_id", taskID, "status", TaskStatusStopped,
		"slaves_confirmed", summary.SlavesConfirmed, "slaves_timed_out", summary.SlavesTimedOut)
	return nil
}

// computeSummaryLocked 计算任务汇总（调用方需持有锁）。
func (tm *TaskManager) computeSummaryLocked(task *TaskState) storage.TaskSummary {
	now := time.Now().UTC()
	summary := storage.TaskSummary{
		TaskID:            task.ID,
		Status:            TaskStatusStopped,
		StartedAt:         &task.StartedAt,
		EndedAt:           &now,
		TargetConcurrency: task.Target,
		CreatedAt:         now,
		StatusCodes:       map[string]uint64{},
	}
	if !task.StartedAt.IsZero() {
		summary.DurationSec = now.Sub(task.StartedAt).Seconds()
	}

	for slaveID, state := range task.Slaves {
		load, statusCodes := tm.slaveLoad(slaveID, state)
		latency := tm.agg.SlaveLatency(slaveID)
		summary.AttemptsTotal += load.AttemptsTotal
		summary.AttemptsFailed += load.AttemptsFailed
		summary.CompletedOK += load.CompletedOK
		summary.CompletedAborted += load.CompletedAborted
		summary.BytesUploaded += load.BytesUploaded
		summary.BytesDownloaded += load.BytesDownloaded
		for code, count := range statusCodes {
			summary.StatusCodes[code] += count
		}
		if state.Confirmed {
			summary.SlavesConfirmed++
		} else {
			summary.SlavesTimedOut++
		}
		summary.Slaves = append(summary.Slaves, storage.TaskSummarySlave{
			TaskID:           task.ID,
			SlaveID:          slaveID,
			Confirmed:        state.Confirmed,
			AttemptsTotal:    load.AttemptsTotal,
			AttemptsFailed:   load.AttemptsFailed,
			CompletedOK:      load.CompletedOK,
			CompletedAborted: load.CompletedAborted,
			BytesUploaded:    load.BytesUploaded,
			BytesDownloaded:  load.BytesDownloaded,
			P50Ms:            latency.P50,
			P95Ms:            latency.P95,
			P99Ms:            latency.P99,
			StatusCodes:      statusCodes,
		})
	}

	latency := tm.agg.GlobalLatency()
	summary.P50Ms = latency.P50
	summary.P95Ms = latency.P95
	summary.P99Ms = latency.P99
	summary.P999Ms = latency.P999
	summary.MaxMs = latency.Max
	summary.Redirect = tm.agg.GlobalRedirectLatency()
	summary.PeakConcurrency = tm.agg.PeakConcurrency(task.ID)

	if summary.DurationSec > 0 {
		// 吞吐速率统一用 bit/s（与 `_bps` 字段同口径）。
		summary.UploadBPS = float64(summary.BytesUploaded) * bitsPerByte / summary.DurationSec
		summary.DownloadBPS = float64(summary.BytesDownloaded) * bitsPerByte / summary.DurationSec
		summary.TotalBPS = summary.UploadBPS + summary.DownloadBPS
	}
	return summary
}

// slaveLoad 返回某个 slave 的累计计数与状态码分布。
func (tm *TaskManager) slaveLoad(slaveID string, state *TaskSlaveState) (metrics.LoadMetrics, map[string]uint64) {
	if state != nil && state.Final != nil && state.Final.Load != nil {
		codes := state.Final.Load.StatusCodes
		if codes == nil {
			codes = map[string]uint64{}
		}
		return *state.Final.Load, codes
	}
	if rep, ok := tm.agg.LatestReport(slaveID); ok && rep.Load != nil {
		codes := rep.Load.StatusCodes
		if codes == nil {
			codes = map[string]uint64{}
		}
		return *rep.Load, codes
	}
	return metrics.LoadMetrics{}, map[string]uint64{}
}

// dispatch 计算配额并为每个 slave 生成指令。
func (tm *TaskManager) dispatch(taskID string, cmdType protocol.CommandType) {
	tm.mu.Lock()
	task, ok := tm.tasks[taskID]
	if !ok {
		tm.mu.Unlock()
		return
	}
	specs := tm.buildSpecsLocked()
	alloc := tm.sched.Allocate(specs)
	tm.agg.SetTaskConcurrency(taskID, alloc.Target)
	defaultLimit := tm.defaultBandwidthBps()
	reportInterval := tm.reportIntervalMs()

	credential := tm.resolveCredentialLocked(task.Spec)
	recordRequests := false
	if raw, err := tm.store.GetSetting("request_log_enabled"); err == nil && raw == "1" {
		recordRequests = true
	}
	now := time.Now().UTC()
	commands := map[string]*protocol.Command{}
	slaveRows := map[string]storage.TaskSlaveRow{}
	for _, rt := range tm.registry.List() {
		if rt.State != string(protocol.SlaveStateTrusted) {
			continue
		}
		if rt.Role == string(protocol.SlaveRoleMonitor) {
			// monitor 角色只观测不压测：不分配配额、不下发压测指令。
			continue
		}
		quota := alloc.Quotas[rt.ID]
		version := tm.sched.NextCommandVersion(rt.ID)
		cmd := &protocol.Command{
			Type:     cmdType,
			Version:  version,
			TaskID:   taskID,
			IssuedAt: now,
			Target:   quota,
			RampSecs: task.RampSecs,
			Settings: protocol.SlaveSettings{
				// 带宽上限：per-slave 覆盖优先（>0），否则用全局缺省标称带宽。
				BandwidthLimitBps: bandwidthLimitFor(rt, defaultLimit),
				DiskWatermark:     diskWatermarkFor(rt),
				ReportIntervalMs:  reportInterval,
				RecordRequests:    recordRequests,
			},
		}
		if cmdType == protocol.CommandStart {
			cmd.Scenario = task.Spec.Scenario
			cmd.Scenario.Credential = credential
			if len(cmd.Scenario.BaselineTargets) > 0 {
				// 基线目标可能引用「已保存目标」：下发前解析成最终 URL/仓库/凭据。
				cmd.Scenario.BaselineTargets = tm.resolveBaselineTargetsLocked(
					cmd.Scenario.BaselineTargets, task.Spec.CredentialID)
			}
		}
		commands[rt.ID] = cmd

		state, ok := task.Slaves[rt.ID]
		if !ok {
			state = &TaskSlaveState{SlaveID: rt.ID}
			task.Slaves[rt.ID] = state
		}
		state.Weight = rt.Weight
		state.Quota = quota
		state.CmdVersion = version
		slaveRows[rt.ID] = storage.TaskSlaveRow{
			TaskID: taskID, SlaveID: rt.ID, Weight: state.Weight,
			Quota: state.Quota, CmdVersion: version,
		}

		tm.registry.SetQuota(rt.ID, quota)
		tm.registry.SetCmdVersion(rt.ID, version)
	}
	tm.mu.Unlock()

	// 落库任务从属记录（数据在锁内取快照，避免与 ConfirmStop 并发读写 map）。
	for slaveID, row := range slaveRows {
		if err := tm.store.UpsertTaskSlave(row); err != nil {
			slog.Warn("写入任务从属记录失败", "task_id", taskID, "slave_id", slaveID, "err", err)
		}
	}

	// 写入待下发指令并唤醒长轮询。
	tm.mu.Lock()
	for slaveID, cmd := range commands {
		tm.commands[slaveID] = cmd
	}
	tm.mu.Unlock()
	for slaveID := range commands {
		tm.signal(slaveID)
	}
}

// BroadcastScript 向指定 slave 下发一次 shell 脚本指令。
//
// 不收集执行状态；若某个 slave 当前有未取走的 start/stop 指令，则跳过，
// 避免覆盖控制指令。返回 sent/skipped。
func (tm *TaskManager) BroadcastScript(slaveIDs []string, script string) (sent, skipped int) {
	now := time.Now().UTC()
	tm.mu.Lock()
	for _, id := range slaveIDs {
		if _, pending := tm.commands[id]; pending {
			skipped++
			continue
		}
		tm.commands[id] = &protocol.Command{
			Type:     protocol.CommandScript,
			Version:  tm.sched.NextCommandVersion(id),
			IssuedAt: now,
			Script:   script,
		}
		sent++
	}
	tm.mu.Unlock()
	for _, id := range slaveIDs {
		tm.signal(id)
	}
	return sent, skipped
}

// BroadcastCleanup 向指定 slave 下发本地压测文件清理指令。
//
// 与脚本指令一样，若某个 slave 当前有未取走的指令则跳过，避免覆盖
// start/stop/abort。返回 sent/skipped。
func (tm *TaskManager) BroadcastCleanup(slaveIDs []string, cleanupID string, before time.Time) (sent, skipped int) {
	now := time.Now().UTC()
	sentIDs := make([]string, 0, len(slaveIDs))
	tm.mu.Lock()
	for _, id := range slaveIDs {
		if pending, exists := tm.commands[id]; exists {
			// 上一次 cleanup 指令可能已经执行完但仍留在队列里（没有
			// ack 清除机制）；允许用新 cleanup 覆盖它。start/stop/abort
			// 等控制指令仍然跳过，避免清理动作覆盖任务控制。
			if pending.Type != protocol.CommandCleanup {
				skipped++
				continue
			}
		}
		tm.commands[id] = &protocol.Command{
			Type:       protocol.CommandCleanup,
			Version:    tm.sched.NextCommandVersion(id),
			IssuedAt:   now,
			CleanupID:  cleanupID,
			BeforeUnix: before.Unix(),
		}
		sentIDs = append(sentIDs, id)
		sent++
	}
	tm.mu.Unlock()
	for _, id := range sentIDs {
		tm.signal(id)
	}
	return sent, skipped
}

// BroadcastSettings 向所有可信 slave 下发一条 settings 指令（热更新本地设置）。
//
// 用途：全局设置（上报间隔等）改动后立即生效，不必等下一个任务启动。
//
// 安全约束：**只在该 slave 当前没有待发指令时下发** ——
// tm.commands 每个 slave 只存一条，覆盖它会丢掉 start/stop/abort 指令，
// 导致任务无法启动或无法停止。
func (tm *TaskManager) BroadcastSettings() int {
	tm.mu.Lock()

	reportInterval := tm.reportIntervalMs()
	defaultLimit := tm.defaultBandwidthBps()
	recordRequests := false
	if raw, err := tm.store.GetSetting("request_log_enabled"); err == nil && raw == "1" {
		recordRequests = true
	}
	now := time.Now().UTC()

	commands := map[string]*protocol.Command{}
	for _, rt := range tm.registry.List() {
		if rt.State != string(protocol.SlaveStateTrusted) {
			continue
		}
		if _, pending := tm.commands[rt.ID]; pending {
			// 有待发指令（通常是 start/stop）：不覆盖，等它被取走后再由下一次下发带上新设置。
			continue
		}
		version := tm.sched.NextCommandVersion(rt.ID)
		commands[rt.ID] = &protocol.Command{
			Type:     protocol.CommandSettings,
			Version:  version,
			IssuedAt: now,
			Settings: protocol.SlaveSettings{
				BandwidthLimitBps: bandwidthLimitFor(rt, defaultLimit),
				DiskWatermark:     diskWatermarkFor(rt),
				ReportIntervalMs:  reportInterval,
				RecordRequests:    recordRequests,
			},
		}
	}
	for slaveID, cmd := range commands {
		tm.commands[slaveID] = cmd
	}
	tm.mu.Unlock()

	for slaveID := range commands {
		tm.signal(slaveID)
	}
	return len(commands)
}

// bandwidthLimitFor 返回下发给 slave 的带宽上限（bit/s）。
//
// per-slave 覆盖值 > 0 时优先；否则继承全局缺省标称带宽（0 表示不限，需把全局值设为 0）。
func bandwidthLimitFor(rt SlaveRuntime, defaultLimit uint64) uint64 {
	if rt.BandwidthLimitBps > 0 {
		return rt.BandwidthLimitBps
	}
	return defaultLimit
}

// diskWatermarkFor 返回下发给 slave 的磁盘水位。
func diskWatermarkFor(rt SlaveRuntime) float64 {
	if rt.DiskWatermark <= 0 || rt.DiskWatermark > 1 {
		return DefaultDiskWatermark
	}
	return rt.DiskWatermark
}

// defaultBandwidthBps 返回全局缺省标称带宽（bit/s）。
func (tm *TaskManager) defaultBandwidthBps() uint64 {
	raw, err := tm.store.GetSetting("bandwidth_limit_bps")
	if err != nil {
		return DefaultBandwidthBps
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return DefaultBandwidthBps
	}
	return v
}

// reportIntervalMs 返回全局上报间隔（毫秒）。
func (tm *TaskManager) reportIntervalMs() int {
	raw, err := tm.store.GetSetting("report_interval_ms")
	if err != nil {
		return 1000
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 1000
	}
	return v
}

// buildSpecsLocked 构造调度所需的 slave 规格（调用方需持有锁）。
func (tm *TaskManager) buildSpecsLocked() []scheduler.SlaveSpec {
	var specs []scheduler.SlaveSpec
	for _, rt := range tm.registry.List() {
		if rt.Role == string(protocol.SlaveRoleMonitor) {
			// monitor 角色不参与压测调度（共识 §1.1）。
			continue
		}
		spec := scheduler.SlaveSpec{
			ID:          rt.ID,
			Weight:      rt.Weight,
			Trusted:     rt.State == string(protocol.SlaveStateTrusted),
			Online:      rt.Online,
			LocalCap:    rt.LocalCap,
			LimitReason: rt.LimitReason,
		}
		if !rt.Online {
			// 掉线 slave 冻结其配额（不重分配给其他 slave）。
			spec.OfflineQuota = rt.Quota
		}
		specs = append(specs, spec)
	}
	return specs
}

// resolveCredentialLocked 解密任务级凭据（调用方需持有锁）。
func (tm *TaskManager) resolveCredentialLocked(spec TaskSpec) *protocol.CredentialSpec {
	return tm.resolveCredentialByIDLocked(spec.CredentialID)
}

// resolveCredentialByIDLocked 按 ID 解密凭据；空 ID 或失败时返回 nil。
func (tm *TaskManager) resolveCredentialByIDLocked(id string) *protocol.CredentialSpec {
	if id == "" || tm.keyring == nil {
		return nil
	}
	row, err := tm.store.GetCredential(id)
	if err != nil {
		slog.Warn("读取凭据失败", "credential_id", id, "err", err)
		return nil
	}
	plain, err := tm.keyring.Decrypt(row.SecretCT, row.SecretNonce)
	if err != nil {
		slog.Warn("解密凭据失败", "credential_id", id, "err", err)
		return nil
	}
	return &protocol.CredentialSpec{
		Kind:     row.Kind,
		Username: row.Username,
		Secret:   string(plain),
	}
}

// resolveBaselineTargetsLocked 把基线目标中的「已保存目标」解析成最终值。
//
// - URL：已保存目标的 base_url（存储时不含 /artifactory）→ 补回上下文根；
// - Repo：目标的仓库路径（目标里显式配置优先）；
// - 凭据：目标自带凭据 > per-target 显式 credential_id > 任务级凭据；
// - Header：原样保留，交给 slave 侧做最高优先级覆盖。
//
// 解析后清空 TargetID/CredentialID，下发给 slave 的只有最终 URL/Repo/Credential。
func (tm *TaskManager) resolveBaselineTargetsLocked(
	targets []protocol.BaselineTarget, taskCredentialID string,
) []protocol.BaselineTarget {
	out := make([]protocol.BaselineTarget, len(targets))
	for i, t := range targets {
		// 不接受调用方直接塞进来的明文凭据：只认 master 解析的结果。
		t.Credential = nil
		if t.TargetID != "" {
			row, err := tm.store.GetTarget(t.TargetID)
			if err != nil {
				slog.Warn("基线目标引用的已保存目标不存在，将使用手填地址",
					"target_id", t.TargetID, "err", err)
			} else {
				t.URL = scenario.ArtifactoryBase(row.BaseURL)
				if row.RepoPath != "" {
					t.Repo = row.RepoPath
				}
				if t.Name == "" {
					t.Name = row.Name
				}
				if t.CredentialID == "" {
					t.CredentialID = row.CredentialID
				}
			}
		}
		credID := t.CredentialID
		if credID == "" {
			credID = taskCredentialID
		}
		if credID != "" {
			t.Credential = tm.resolveCredentialByIDLocked(credID)
		}
		t.TargetID = ""
		t.CredentialID = ""
		out[i] = t
	}
	return out
}

// Rebalance 按当前权重重新分配配额并下发 target 指令。
//
// 用于运行中修改 slave 权重：不重新 start，只发新的配额，各 slave 从自身
// 当前实际并发按过渡时长平滑调整。
func (tm *TaskManager) Rebalance() {
	tm.mu.Lock()
	taskID := ""
	for _, task := range tm.tasks {
		if task.Status == TaskStatusRunning {
			taskID = task.ID
			break
		}
	}
	tm.mu.Unlock()
	if taskID == "" {
		return
	}
	tm.dispatch(taskID, protocol.CommandTarget)
}

// NextCommand 返回待下发给 slave 的指令（版本号大于 lastVersion 时）。
func (tm *TaskManager) NextCommand(slaveID string, lastVersion uint64) (*protocol.Command, bool) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	cmd, ok := tm.commands[slaveID]
	if !ok || cmd.Version <= lastVersion {
		return nil, false
	}
	copied := *cmd
	return &copied, true
}

// WaitCommand 等待新指令（长轮询用）。
func (tm *TaskManager) WaitCommand(ctx context.Context, slaveID string, lastVersion uint64, timeout time.Duration) (*protocol.Command, bool) {
	if cmd, ok := tm.NextCommand(slaveID, lastVersion); ok {
		return cmd, true
	}
	tm.signalFor(slaveID).wait(ctx, timeout)
	return tm.NextCommand(slaveID, lastVersion)
}

// signal 唤醒某个 slave 的长轮询。
func (tm *TaskManager) signal(slaveID string) {
	tm.signalFor(slaveID).broadcast()
}

// signalFor 返回（必要时创建）某个 slave 的唤醒信号。
func (tm *TaskManager) signalFor(slaveID string) *slaveSignal {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	sig, ok := tm.signals[slaveID]
	if !ok {
		sig = newSlaveSignal()
		tm.signals[slaveID] = sig
	}
	return sig
}

// stopTimeoutDuration 返回当前生效的优雅停止等待上限。
//
// 优先读全局设置 `stop_timeout_seconds`（可在运行时调整，改完立即对下一次停止生效），
// 取值范围 5~300 秒；未配置或非法时用构造时的缺省值（30s）。
func (tm *TaskManager) stopTimeoutDuration() time.Duration {
	tm.timeoutMu.RLock()
	override := tm.stopTimeoutOverride
	fallback := tm.stopTimeout
	tm.timeoutMu.RUnlock()

	if override != nil {
		return *override
	}
	if raw, err := tm.store.GetSetting("stop_timeout_seconds"); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && v >= 5 && v <= 300 {
			return time.Duration(v) * time.Second
		}
	}
	return fallback
}

// SetStopTimeout 显式设置优雅停止的等待上限（优先于全局设置 stop_timeout_seconds）。
func (tm *TaskManager) SetStopTimeout(d time.Duration) {
	tm.timeoutMu.Lock()
	defer tm.timeoutMu.Unlock()
	tm.stopTimeout = d
	tm.stopTimeoutOverride = &d
}

// Get 返回任务状态。
func (tm *TaskManager) Get(taskID string) (TaskState, bool) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	task, ok := tm.tasks[taskID]
	if !ok {
		return TaskState{}, false
	}
	return *task, true
}

// Active 返回当前运行中的任务（如果有）。
func (tm *TaskManager) Active() (TaskState, bool) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	for _, task := range tm.tasks {
		if task.Status == TaskStatusRunning || task.Status == TaskStatusStopping {
			return *task, true
		}
	}
	return TaskState{}, false
}

// List 返回全部任务（按创建时间倒序）。
func (tm *TaskManager) List() []TaskState {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	out := make([]TaskState, 0, len(tm.tasks))
	for _, task := range tm.tasks {
		out = append(out, *task)
	}
	return out
}

// LoadTask 把数据库中的任务载入内存（master 重启后恢复）。
func (tm *TaskManager) LoadTask() error {
	rows, err := tm.store.ListTasks("", 0)
	if err != nil {
		return err
	}
	for _, row := range rows {
		tm.mu.Lock()
		if _, exists := tm.tasks[row.ID]; !exists {
			tm.tasks[row.ID] = &TaskState{
				ID:       row.ID,
				Kind:     row.Kind,
				Status:   row.Status,
				Target:   row.TargetConcurrency,
				RampSecs: row.RampSeconds,
				Slaves:   map[string]*TaskSlaveState{},
			}
		}
		tm.mu.Unlock()
	}
	return nil
}

// IsRunning 判断任务是否正在运行（含停止中）。
//
// 运行中的任务不允许删除 —— 否则 slave 还在跑，数据却被清掉了。
func (tm *TaskManager) IsRunning(taskID string) bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	task, ok := tm.tasks[taskID]
	if !ok {
		return false
	}
	return task.Status == TaskStatusRunning || task.Status == TaskStatusStopping
}

// SlaveConfirmation 返回某任务已确认与超时的 slave 数。
//
// 只有「停止中」及之后才有「确认/超时」语义：任务还在 running 时，
// slave 只是尚未回 stop/ack，把它算成「超时」会误导用户
// （界面上出现过「已确认 0（超时 1）」这种运行中任务的错误提示）。
func (tm *TaskManager) SlaveConfirmation(taskID string) (confirmed int, timedOut int) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	task, ok := tm.tasks[taskID]
	if !ok || task.Status == TaskStatusRunning || task.Status == TaskStatusDraft {
		return 0, 0
	}
	for _, st := range task.Slaves {
		if st.Confirmed {
			confirmed++
		}
	}
	// 停止超时时间未到之前，未确认的 slave 只是「还没回 ack」，不能算超时；
	// 否则界面上会立刻出现「已确认 0 · 超时 1」这种误导性提示。
	if task.Status == TaskStatusStopping && !task.StopDeadline.IsZero() && time.Now().Before(task.StopDeadline) {
		return confirmed, 0
	}
	return confirmed, len(task.Slaves) - confirmed
}

// publishTask 广播任务状态变化。
func (tm *TaskManager) publishTask(taskID string) {
	if tm.events == nil {
		return
	}
	tm.mu.Lock()
	task, ok := tm.tasks[taskID]
	if !ok {
		tm.mu.Unlock()
		return
	}
	confirmed := 0
	for _, st := range task.Slaves {
		if st.Confirmed {
			confirmed++
		}
	}
	timedOut := 0
	if task.Status == TaskStatusStopping && !task.StopDeadline.IsZero() && !time.Now().Before(task.StopDeadline) {
		timedOut = len(task.Slaves) - confirmed
	}
	payload := map[string]any{
		"id":                 task.ID,
		"kind":               task.Kind,
		"status":             task.Status,
		"target_concurrency": task.Target,
		"confirmed":          confirmed,
		"timed_out":          timedOut,
		"error":              "",
	}
	tm.mu.Unlock()
	tm.events.Publish(EventTask, payload)
}
