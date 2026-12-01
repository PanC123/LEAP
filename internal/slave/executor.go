package slave

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PanC123/LEAP/internal/filepool"
	"github.com/PanC123/LEAP/internal/limiter"
	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/scenario"
)

// 执行器参数常量。
const (
	// controlTickInterval 是并发控制 tick 的间隔（架构文档 §4.4）。
	controlTickInterval = 200 * time.Millisecond
	// fileGenInterval 是后台补文件的间隔。
	fileGenInterval = 500 * time.Millisecond
	// fileBufferAhead 是文件就绪数相对期望并发的富余量。
	fileBufferAhead = 2
	// retryYieldDelay 是失败重试前的**固定调度让出点**（1ms）。
	//
	// 它不是退避策略（延迟恒定，不随失败次数增长）；
	// 保留它是因为 100 槽位 × 0.2ms 失败响应 ≈ 50 万次/秒，
	// 会打满 CPU 并饿死采样 goroutine，导致指标本身失真（架构文档 §4.6.1）。
	retryYieldDelay = 1 * time.Millisecond
	// defaultRequestTimeout 是单次 HTTP 请求的默认超时。
	defaultRequestTimeout = 300 * time.Second
)

// 错误哨兵。
var (
	// ErrNoPlan 表示尚未设置执行计划。
	ErrNoPlan = errors.New("尚未设置执行计划")
	// ErrAlreadyStarted 表示执行器已经启动。
	ErrAlreadyStarted = errors.New("执行器已经启动")
)

// Slot 是一个并发槽位。
//
// Retiring 只能由执行器在持锁状态下读写。
type Slot struct {
	ID       int
	File     filepool.File
	Plan     scenario.SlotPlan
	Retiring bool // 收缩标记：当前请求完成后退出
	Done     chan struct{}
}

// ExecutorConfig 是执行器的构造参数。
type ExecutorConfig struct {
	TaskID   string
	SlaveID  string
	Counters *Counters
	Tracker  *limiter.BandwidthTracker
	Pool     *filepool.Pool
	// Credential 是目标凭据（基线场景的请求头需要它）。
	Credential     *scenario.Credential
	Watermark      float64
	RequestTimeout time.Duration
	MaxConcurrency int
}

// Executor 是并发执行器。
//
// 槽位生命周期：Reconcile 按 ramp 的期望值增删槽位；收缩时把多余槽位标记
// Retiring，槽位在当前请求完成后退出。
type Executor struct {
	mu       sync.Mutex
	slots    map[int]*Slot
	ramp     *RampController
	counters *Counters
	pool     *filepool.Pool
	tracker  *limiter.BandwidthTracker
	client   atomic.Pointer[http.Client]

	taskID         string
	slaveID        string
	credential     *scenario.Credential
	watermark      float64
	requestTimeout time.Duration
	plan           scenario.Plan
	maven          *scenario.MavenPlan
	quota          int
	limitReason    string
	stopping       bool
	started        bool

	usedFiles  map[int]bool
	fileCursor int

	ctx      context.Context
	cancel   context.CancelFunc
	stopCh   chan struct{}
	stopOnce sync.Once
	finished atomic.Bool
	wg       sync.WaitGroup
}

// NewExecutor 创建执行器。
func NewExecutor(cfg ExecutorConfig) *Executor {
	watermark := cfg.Watermark
	if watermark <= 0 || watermark > 1 {
		watermark = limiter.DefaultDiskWatermark
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	e := &Executor{
		slots:          map[int]*Slot{},
		ramp:           NewRampController(),
		counters:       cfg.Counters,
		pool:           cfg.Pool,
		tracker:        cfg.Tracker,
		taskID:         cfg.TaskID,
		slaveID:        cfg.SlaveID,
		credential:     cfg.Credential,
		watermark:      watermark,
		requestTimeout: timeout,
		usedFiles:      map[int]bool{},
		limitReason:    limiter.ReasonNone,
		stopCh:         make(chan struct{}),
	}
	e.client.Store(newHTTPClient(maxInt(cfg.MaxConcurrency, 1), timeout))
	return e
}

// newHTTPClient 创建可复用的 HTTP 客户端。
//
// MaxIdleConnsPerHost = 目标并发 × 2（架构文档 §8.5 规则 6）。
func newHTTPClient(maxConcurrency int, timeout time.Duration) *http.Client {
	transport := &http.Transport{
		MaxIdleConns:        maxConcurrency * 2,
		MaxIdleConnsPerHost: maxConcurrency * 2,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}
	return &http.Client{
		Transport: newRedirectTracer(transport),
		Timeout:   timeout,
	}
}

// underlyingTransport 取出被 redirectTracer 包装的底层 *http.Transport。
func underlyingTransport(rt http.RoundTripper) *http.Transport {
	if tracer, ok := rt.(*redirectTracer); ok {
		rt = tracer.base
	}
	transport, _ := rt.(*http.Transport)
	return transport
}

// Start 启动执行（幂等）：按 Plan 构造槽位池并进入 ramp 控制。
func (e *Executor) Start(ctx context.Context, plan scenario.Plan) error {
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return ErrAlreadyStarted
	}
	e.started = true
	e.plan = plan
	e.maven = plan.Maven
	e.ctx, e.cancel = context.WithCancel(ctx)
	runCtx := e.ctx
	e.mu.Unlock()

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		// 阶段执行器禁止裸 panic：兜底 recover，避免拖垮整个 slave 进程。
		defer func() {
			if r := recover(); r != nil {
				slog.Error("阶段执行 panic", "err", fmt.Sprint(r))
			}
		}()
		e.runPhases(runCtx)
		e.finished.Store(true)
	}()
	return nil
}

// TaskID 返回当前任务 ID。
func (e *Executor) TaskID() string {
	return e.taskID
}

// Finished 返回任务是否已跑完。
//
// 只对**有限任务**（基线：逐目标串行 × N 轮）有意义；
// 连续任务（上传/下载/混合/拨测）会一直循环，直到收到停止指令。
func (e *Executor) Finished() bool {
	e.mu.Lock()
	finite := e.plan.Baseline != nil
	e.mu.Unlock()
	return finite && e.finished.Load()
}

// Adjust 调整目标并发（走同一 ramp 路径）。
func (e *Executor) Adjust(target int, rampSecs int) {
	e.mu.Lock()
	e.quota = target
	e.mu.Unlock()
	e.ramp.SetTarget(target, rampSecs, time.Now())
	e.ensureClientCapacity(target)
}

// Stop 优雅停止：停止发起新请求，等在途完成。
func (e *Executor) Stop() {
	e.mu.Lock()
	if e.stopping {
		e.mu.Unlock()
		return
	}
	e.stopping = true
	e.mu.Unlock()
	e.stopOnce.Do(func() { close(e.stopCh) })
	e.ramp.Freeze(time.Now())
}

// Abort 强制停止：取消 ctx，在途请求立即失败。
func (e *Executor) Abort() {
	e.mu.Lock()
	e.stopping = true
	cancel := e.cancel
	e.mu.Unlock()
	e.ramp.Freeze(time.Now())
	if cancel != nil {
		cancel()
	}
}

// Wait 等待所有槽位退出（优雅停止后调用，用于发送 stop/ack）。
func (e *Executor) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

// Stats 返回当前实际并发与受限原因。
func (e *Executor) Stats() (actual int, target int, limitReason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.slots), e.quota, e.limitReason
}

// LocalCap 返回当前本地上限与受限原因（供上报使用）。
func (e *Executor) LocalCap() (int, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.localCapLocked()
}

// SetPool 绑定文件池。
func (e *Executor) SetPool(pool *filepool.Pool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pool = pool
}

// runPhases 按计划依次执行各阶段。
func (e *Executor) runPhases(ctx context.Context) {
	// 基线场景是任务的特殊形态：并发固定 1、逐目标串行、循环 N 次。
	if e.plan.Baseline != nil {
		e.runBaseline(ctx, e.plan.Baseline)
		return
	}
	if e.plan.Maven != nil {
		e.runMaven(ctx)
		return
	}
	for _, phase := range e.plan.Phases {
		if ctx.Err() != nil || e.stopped() {
			return
		}
		if phase.Kind == scenario.PhaseSweep {
			e.runSweep(ctx, phase)
			continue
		}
		e.runContinuous(ctx, phase)
	}
}

// runBaseline 执行基线测试：逐目标串行、循环 N 次，每个目标先上传再下载。
//
// 路径规则：<目标 URL>/<仓库路径>/bench/<测试ID>/<slaveID>/baseline-<轮次>.data
func (e *Executor) runBaseline(ctx context.Context, plan *scenario.BaselinePlan) {
	e.mu.Lock()
	pool := e.pool
	e.mu.Unlock()
	if pool == nil {
		// 不静默：无文件池意味着基线无从上传，必须显式报错（否则任务会一直 running 却零请求）。
		slog.Error("基线场景缺少文件池：无法上传文件", "task_id", e.taskID)
		return
	}
	e.ensureFiles(1)

	for iter := 0; iter < plan.Iterations; iter++ {
		for ti, target := range plan.Targets {
			if ctx.Err() != nil {
				return
			}
			url := baselineFileURL(target, e.taskID, e.slaveID, iter)
			// 基线场景的认证优先级：per-target Header > per-target 凭据 > 任务级凭据。
			// （已保存目标可以各自挂不同账号；未配置时回落到任务级凭据。）
			cred := e.credential
			if target.Credential != nil {
				cred = target.Credential
			}
			headers := scenario.AuthHeaders(cred)
			for k, v := range target.Header {
				headers[k] = v
			}
			slot := &Slot{
				ID:   ti,
				Plan: scenario.SlotPlan{Index: 0, Direction: scenario.DirectionUpload, FileIndex: 0},
				Done: make(chan struct{}),
			}
			slot.Plan.Request = scenario.Request{
				Method:     http.MethodPut,
				URL:        url,
				Header:     headers,
				UploadSize: plan.FileSize,
			}
			e.execRequest(ctx, slot)

			slot.Plan = scenario.SlotPlan{Index: 0, Direction: scenario.DirectionDownload, FileIndex: 0}
			slot.Plan.Request = scenario.Request{Method: http.MethodGet, URL: url, Header: headers}
			e.execRequest(ctx, slot)
		}
	}
}

// baselineFileURL 拼出基线测试的数据文件 URL。
func baselineFileURL(target scenario.BaselineTarget, taskID, slaveID string, iteration int) string {
	base := strings.TrimSuffix(target.URL, "/")
	repo := strings.Trim(target.Repo, "/")
	prefix := base
	if repo != "" {
		prefix = base + "/" + repo
	}
	return fmt.Sprintf("%s/%s/%s/%s/baseline-%d.data",
		prefix, scenario.FilePathPrefix, url.PathEscape(taskID), url.PathEscape(slaveID), iteration)
}

// runSweep 执行一次性阶段（种子上传）：所有槽位各执行一次。
func (e *Executor) runSweep(ctx context.Context, phase scenario.PhasePlan) {
	slots := phase.Seed
	if len(slots) == 0 {
		slots = phase.Slots
	}
	if len(slots) == 0 {
		return
	}
	// 种子上传前必须保证文件已就绪，否则请求会一直失败重试。
	e.ensureFiles(len(slots))

	var wg sync.WaitGroup
	for i := range slots {
		wg.Add(1)
		go func(sp scenario.SlotPlan) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					slog.Error("种子上传槽位 panic", "err", fmt.Sprint(r))
				}
			}()
			s := &Slot{ID: sp.Index, Plan: sp, Done: make(chan struct{})}
			defer close(s.Done)
			e.execRequest(ctx, s)
		}(slots[i])
	}
	wg.Wait()
}

// runContinuous 执行连续阶段：控制 tick 驱动槽位增减，直到 ctx 结束。
func (e *Executor) runContinuous(ctx context.Context, phase scenario.PhasePlan) {
	e.ensureFiles(len(phase.Slots))

	ticker := time.NewTicker(controlTickInterval)
	defer ticker.Stop()
	genTicker := time.NewTicker(fileGenInterval)
	defer genTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			e.reconcile(0)
			return
		case <-e.stopCh:
			// 优雅停止：不再增删槽位，已有槽位在请求完成后自然退出。
			return
		case <-ticker.C:
			e.tick(time.Now())
		case <-genTicker.C:
			e.generateFiles()
		}
	}
}

// tick 推进一帧控制循环：算本地上限 → ramp 期望值 → 实际槽位数。
func (e *Executor) tick(now time.Time) {
	e.mu.Lock()
	filesReady, diskCap := e.constraintInputsLocked()
	quota := e.quota
	e.mu.Unlock()

	local := limiter.ComputeLocalCap(limiter.LocalInput{
		Quota:           quota,
		FilesReady:      filesReady,
		DiskCap:         diskCap,
		BandwidthCap:    e.bandwidthCap(),
		BandwidthLocked: e.bandwidthLocked(),
	})

	desired := e.ramp.Tick(now, local.Cap)
	actual := desired
	if filesReady < actual {
		actual = filesReady
	}

	e.mu.Lock()
	e.limitReason = local.Reason
	e.mu.Unlock()
	e.counters.SetConcurrency(actual, quota)

	e.reconcile(actual)
}

// constraintInputsLocked 返回文件就绪数与磁盘上限（调用方需持有锁）。
func (e *Executor) constraintInputsLocked() (filesReady int, diskCap int) {
	if e.pool == nil {
		// 无文件场景（拨测）：不受文件与磁盘约束。
		return 1 << 30, 1 << 30
	}
	filesReady = e.pool.ReadyCount()
	diskCap = 1 << 30
	total, used, err := e.pool.DiskUsage()
	if err == nil {
		diskCap, _ = limiter.DiskCap(limiter.DiskInput{
			TotalBytes: total,
			UsedBytes:  used,
			Watermark:  e.watermark,
			FileSize:   e.pool.FileSize(),
			FilesReady: filesReady,
		})
	}
	return filesReady, diskCap
}

// bandwidthCap 返回带宽上限（锁定时为锁定瞬间的并发）。
func (e *Executor) bandwidthCap() int {
	if e.tracker == nil {
		return 1 << 30
	}
	state := e.tracker.State()
	if !state.Locked {
		return 1 << 30
	}
	return state.LockedAtConc
}

// bandwidthLocked 返回带宽是否处于锁定状态。
func (e *Executor) bandwidthLocked() bool {
	if e.tracker == nil {
		return false
	}
	return e.tracker.IsLocked()
}

// localCapLocked 计算当前本地上限（调用方需持有锁）。
func (e *Executor) localCapLocked() (int, string) {
	filesReady, diskCap := e.constraintInputsLocked()
	local := limiter.ComputeLocalCap(limiter.LocalInput{
		Quota:           e.quota,
		FilesReady:      filesReady,
		DiskCap:         diskCap,
		BandwidthCap:    e.bandwidthCap(),
		BandwidthLocked: e.bandwidthLocked(),
	})
	return local.Cap, local.Reason
}

// reconcile 把槽位数收敛到 actual。
func (e *Executor) reconcile(actual int) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.stopping {
		// 停止中：不再新增槽位，已有槽位在请求完成后自然退出。
		e.ramp.SetRunning(len(e.slots))
		return
	}
	if actual < 0 {
		actual = 0
	}
	cur := len(e.slots)
	switch {
	case actual > cur:
		for i := cur; i < actual; i++ {
			e.startSlotLocked(i)
		}
	case actual < cur:
		ids := e.slotIDsLocked()
		for _, id := range ids[len(ids)-(cur-actual):] {
			e.slots[id].Retiring = true
		}
	}
	e.ramp.SetRunning(len(e.slots))
}

// startSlotLocked 启动一个新槽位（调用方需持有锁）。
func (e *Executor) startSlotLocked(id int) {
	if e.maven != nil {
		slot := &Slot{
			ID: id,
			Plan: scenario.SlotPlan{
				Index: id, Direction: scenario.DirectionDownload, FileIndex: -1,
			},
			Done: make(chan struct{}),
		}
		e.slots[id] = slot
		e.wg.Add(1)
		go e.runMavenSlot(e.ctx, slot)
		return
	}
	slots := e.continuousPlanLocked()
	if slots == nil || id >= len(slots) {
		return
	}
	sp := slots[id]
	slot := &Slot{
		ID:   id,
		Plan: sp,
		Done: make(chan struct{}),
	}
	if fileIdx := e.allocFileLocked(); fileIdx >= 0 {
		slot.File = filepool.File{
			Index: fileIdx,
			Path:  e.pool.Path(fileIdx),
			Size:  e.pool.FileSize(),
		}
	}
	e.slots[id] = slot

	ctx := e.ctx
	e.wg.Add(1)
	go e.runSlot(ctx, slot)
}

// continuousPlanLocked 返回连续阶段的槽位清单（调用方需持有锁）。
func (e *Executor) continuousPlanLocked() []scenario.SlotPlan {
	for i := len(e.plan.Phases) - 1; i >= 0; i-- {
		if e.plan.Phases[i].Kind == scenario.PhaseContinuous {
			return e.plan.Phases[i].Slots
		}
	}
	return nil
}

// allocFileLocked 分配一个尚未被占用的文件序号（调用方需持有锁）。
func (e *Executor) allocFileLocked() int {
	if e.pool == nil {
		return -1
	}
	total := e.pool.TargetCount()
	if total <= 0 {
		return -1
	}
	for i := 0; i < total; i++ {
		idx := (e.fileCursor + i) % total
		if !e.usedFiles[idx] {
			e.usedFiles[idx] = true
			e.fileCursor = (idx + 1) % total
			return idx
		}
	}
	// 所有文件都被占用（文件数少于槽位数）：复用游标位置。
	idx := e.fileCursor
	e.fileCursor = (e.fileCursor + 1) % total
	return idx
}

// releaseFileLocked 归还槽位占用的文件（调用方需持有锁）。
func (e *Executor) releaseFileLocked(idx int) {
	if idx >= 0 {
		delete(e.usedFiles, idx)
	}
}

// slotIDsLocked 返回槽位 ID 列表（升序，调用方需持有锁）。
func (e *Executor) slotIDsLocked() []int {
	ids := make([]int, 0, len(e.slots))
	for id := range e.slots {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

// runMaven 执行 Maven 回放场景：槽位数由 ramp 控制，每个槽位循环全部请求。
func (e *Executor) runMaven(ctx context.Context) {
	ticker := time.NewTicker(controlTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			e.reconcile(0)
			return
		case <-e.stopCh:
			return
		case <-ticker.C:
			e.tick(time.Now())
		}
	}
}

// runMavenSlot 顺序循环请求列表；失败只记录并继续。
func (e *Executor) runMavenSlot(ctx context.Context, s *Slot) {
	defer e.wg.Done()
	defer close(s.Done)
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Maven 槽位 panic", "slot_id", s.ID, "err", fmt.Sprint(r))
		}
		e.releaseSlot(s)
	}()
	maven := e.maven
	if maven == nil || len(maven.Requests) == 0 {
		return
	}
	for {
		for _, req := range maven.Requests {
			if e.isStopping() || ctx.Err() != nil {
				return
			}
			e.execMavenAttempt(ctx, s, req)
		}
	}
}

// execMavenAttempt 执行一次 Maven 下载请求；不重试、不释放槽位。
func (e *Executor) execMavenAttempt(ctx context.Context, s *Slot, req scenario.MavenRequest) {
	headers := make(map[string]string, len(req.Headers)+4)
	for k, v := range req.Headers {
		headers[k] = v
	}
	// 回放使用 LEAP 预配置凭据，不依赖录制时抓到的 Authorization。
	for k, v := range scenario.AuthHeaders(e.credential) {
		headers[k] = v
	}
	s.Plan.Direction = scenario.DirectionDownload
	s.Plan.FileIndex = -1
	s.Plan.Request = scenario.Request{
		Method: req.Method,
		URL:    req.URL,
		Header: headers,
	}

	start := time.Now()
	status, nbytes, reqURL, host, ip, err := e.do(ctx, s)
	dur := time.Since(start)
	e.counters.RecordAttempt(s.Plan.Direction, dur, status, err)
	failed := err != nil || status >= 400
	e.counters.RecordDestination(host, ip, string(s.Plan.Direction), nbytes, failed)
	e.counters.RecordRequest(protocol.RequestRecord{
		TS:         start.UTC(),
		Direction:  string(s.Plan.Direction),
		Method:     s.Plan.Request.Method,
		URL:        reqURL,
		Host:       host,
		IP:         ip,
		Status:     status,
		DurationMs: float64(dur.Microseconds()) / 1000,
		Bytes:      nbytes,
		Error:      errorString(err),
	})
	if err == nil && status < 400 {
		e.counters.RecordCompleted(s.Plan.Direction, nbytes)
	}
	// 失败不重试，继续请求列表中的下一条。
}

// runSlot 是槽位主循环。
func (e *Executor) runSlot(ctx context.Context, s *Slot) {
	defer e.wg.Done()
	defer close(s.Done)
	defer func() {
		if r := recover(); r != nil {
			slog.Error("槽位 panic", "slot_id", s.ID, "err", fmt.Sprint(r))
		}
		e.releaseSlot(s)
	}()

	for {
		// ① 停止语义：不再发起新请求，已发出的请求跑完
		if e.isStopping() || ctx.Err() != nil {
			return
		}
		// ② 收缩语义：当前请求完成后退出
		if e.isRetiring(s.ID) {
			return
		}
		e.execRequest(ctx, s)
	}
}

// releaseSlot 在槽位退出时回收槽位与文件。
func (e *Executor) releaseSlot(s *Slot) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.slots, s.ID)
	e.releaseFileLocked(s.Plan.FileIndex)
	e.ramp.SetRunning(len(e.slots))
}

// stopped 返回是否已进入停止态。
func (e *Executor) stopped() bool {
	select {
	case <-e.stopCh:
		return true
	default:
		return false
	}
}

// isStopping 返回是否处于停止状态。
func (e *Executor) isStopping() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopping
}

// isRetiring 返回槽位是否被标记为收缩。
func (e *Executor) isRetiring(id int) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	slot, ok := e.slots[id]
	return ok && slot.Retiring
}

// execRequest 执行一次逻辑操作：失败则**在同槽位内无限立即重试**。
//
// 关键语义（架构文档 D-4）：
//   - 重试不释放并发槽位；
//   - 每次尝试都计入尝试级统计与 histogram；
//   - 完成级只在最终成功（或被中止）时计数。
func (e *Executor) execRequest(ctx context.Context, s *Slot) {
	for {
		if e.isStopping() || ctx.Err() != nil {
			return
		}
		start := time.Now()
		status, nbytes, reqURL, host, ip, err := e.do(ctx, s)
		dur := time.Since(start)

		e.counters.RecordAttempt(s.Plan.Direction, dur, status, err)
		failed := err != nil || status >= 400
		e.counters.RecordDestination(host, ip, string(s.Plan.Direction), nbytes, failed)
		e.counters.RecordRequest(protocol.RequestRecord{
			TS:         start.UTC(),
			Direction:  string(s.Plan.Direction),
			Method:     s.Plan.Request.Method,
			URL:        reqURL,
			Host:       host,
			IP:         ip,
			Status:     status,
			DurationMs: float64(dur.Microseconds()) / 1000,
			Bytes:      nbytes,
			Error:      errorString(err),
		})

		if err == nil && status < 400 {
			e.counters.RecordCompleted(s.Plan.Direction, nbytes)
			if s.Plan.Direction == scenario.DirectionUpload && s.Plan.FileIndex >= 0 && e.pool != nil && !e.plan.UniqueUpload {
				if err := e.pool.MarkUploaded(s.Plan.FileIndex); err != nil {
					slog.Warn("写上传标记失败", "file_index", s.Plan.FileIndex, "err", err)
				}
			}
			return
		}

		// 失败 → 立即重试（固定 1ms 让出点，不释放槽位）。
		time.Sleep(retryYieldDelay)
	}
}

// do 执行一次 HTTP 尝试，返回状态码、传输字节数、最终 URL/host 与远端 IP。
//
// host/ip 用于「目标流量 Top」统计：下载经过 302 跳到对象存储时，最终 host 才是
// 真正产生大流量的目标，不能用原始 Artifactory 地址代替。
func (e *Executor) do(ctx context.Context, s *Slot) (status int, nbytes int64, reqURL, host, ip string, err error) {
	req := s.Plan.Request
	target := scenario.RenderURL(req.URL, e.taskID, e.slaveID, s.Plan.FileIndex)
	// 独立文件名模式：每个请求生成新的对象路径，避免固定路径覆盖触发
	// Artifactory auto-trashcan / 属性设置竞争。失败重试也会换新路径。
	if e.plan.UniqueUploadPath && s.Plan.Direction == scenario.DirectionUpload && req.UploadSize > 0 {
		if uniqueTarget, pathErr := appendUniquePathSuffix(target, nextUniquePathSuffix()); pathErr == nil {
			target = uniqueTarget
		} else {
			slog.Warn("生成唯一上传路径失败，使用原路径", "err", pathErr)
		}
	}
	reqURL = target
	if u, parseErr := url.Parse(target); parseErr == nil {
		host = u.Hostname()
	}

	// 本请求的重定向跳记录器：注入 context，由 redirectTracer 逐跳写入。
	// defer 保证任何返回路径（成功/失败/panic 前的 error）都把 3xx 跳计入独立桶。
	rec := newRedirectRecorder()
	defer func() {
		for _, hop := range redirectedHops(rec.hopsSnapshot()) {
			e.counters.RecordRedirect(hop.dur, hop.status)
		}
	}()
	ctx = withRedirectRecorder(ctx, rec)

	// 记录最终连接的远端 IP；重定向时会更新为最后一跳。
	var remoteAddr string
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			if info.Conn != nil {
				remoteAddr = info.Conn.RemoteAddr().String()
			}
		},
	}
	ctx = httptrace.WithClientTrace(ctx, trace)

	var body io.Reader
	if req.UploadSize > 0 && e.plan.UniqueUpload && s.Plan.Direction == scenario.DirectionUpload {
		seed := uniqueSeed(e.taskID, e.slaveID, fmt.Sprintf("%d", s.Plan.Index), time.Now().Format(time.RFC3339Nano))
		body = newUniqueUploadBody(req.UploadSize, seed)
	} else if req.UploadSize > 0 && s.Plan.FileIndex >= 0 && e.pool != nil {
		f, openErr := os.Open(e.pool.Path(s.Plan.FileIndex))
		if openErr != nil {
			return 0, 0, reqURL, host, "", fmt.Errorf("打开上传文件失败: %w", openErr)
		}
		defer f.Close()
		body = f
	} else if req.Body != "" {
		// 固定请求体（拨测场景）：PUT/POST 携带指定内容。
		body = strings.NewReader(req.Body)
	}

	httpReq, err := http.NewRequestWithContext(ctx, req.Method, target, body)
	if err != nil {
		return 0, 0, reqURL, host, "", fmt.Errorf("构造请求失败: %w", err)
	}
	for k, v := range req.Header {
		httpReq.Header.Set(k, v)
	}
	switch {
	case req.UploadSize > 0 && s.Plan.FileIndex >= 0 && (e.pool != nil || e.plan.UniqueUpload):
		httpReq.ContentLength = req.UploadSize
	case req.Body != "":
		httpReq.ContentLength = int64(len(req.Body))
	}

	resp, err := e.client.Load().Do(httpReq)
	if err != nil {
		return 0, 0, reqURL, host, hostOnly(remoteAddr), err
	}
	defer resp.Body.Close()
	reqURL = resp.Request.URL.String()
	host = resp.Request.URL.Hostname()
	ip = hostOnly(remoteAddr)

	if s.Plan.Direction == scenario.DirectionDownload {
		n, copyErr := io.Copy(io.Discard, resp.Body)
		if copyErr != nil {
			return resp.StatusCode, n, reqURL, host, ip, copyErr
		}
		return resp.StatusCode, n, reqURL, host, ip, nil
	}

	// 上传方向：响应体读空以便连接复用；计字节用请求体大小。
	if _, copyErr := io.Copy(io.Discard, resp.Body); copyErr != nil {
		return resp.StatusCode, 0, reqURL, host, ip, copyErr
	}
	return resp.StatusCode, req.UploadSize, reqURL, host, ip, nil
}

// hostOnly 去掉 RemoteAddr 的端口；IPv6 也兼容。
func hostOnly(addr string) string {
	if addr == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

// errorString 把 error 转成适合落库的短文本。
func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// generateFiles 维持文件就绪数不少于「期望并发 + 富余量」。
func (e *Executor) generateFiles() {
	if e.plan.UniqueUpload {
		return
	}
	e.mu.Lock()
	pool := e.pool
	watermark := e.watermark
	e.mu.Unlock()
	if pool == nil {
		return
	}

	ready := pool.ReadyCount()
	desired := e.ramp.Running() + fileBufferAhead
	total, used, err := pool.DiskUsage()
	if err == nil {
		diskCap, _ := limiter.DiskCap(limiter.DiskInput{
			TotalBytes: total,
			UsedBytes:  used,
			Watermark:  watermark,
			FileSize:   pool.FileSize(),
			FilesReady: ready,
		})
		if desired > diskCap {
			desired = diskCap
		}
	}
	if desired <= ready {
		return
	}
	if _, err := pool.GenerateUpTo(desired); err != nil {
		slog.Warn("后台补文件失败", "err", err)
	}
}

// ensureFiles 同步补足文件到 want 个（受磁盘上限约束）。
func (e *Executor) ensureFiles(want int) {
	if e.plan.UniqueUpload {
		return
	}
	e.mu.Lock()
	pool := e.pool
	watermark := e.watermark
	e.mu.Unlock()
	if pool == nil || want <= 0 {
		return
	}
	for {
		ready := pool.ReadyCount()
		if ready >= want {
			return
		}
		target := want
		total, used, err := pool.DiskUsage()
		if err == nil {
			diskCap, _ := limiter.DiskCap(limiter.DiskInput{
				TotalBytes: total,
				UsedBytes:  used,
				Watermark:  watermark,
				FileSize:   pool.FileSize(),
				FilesReady: ready,
			})
			if diskCap < target {
				target = diskCap
			}
		}
		if target <= ready {
			return
		}
		generated, err := pool.GenerateUpTo(target)
		if err != nil {
			slog.Warn("补文件失败", "err", err)
			return
		}
		if generated == 0 {
			return
		}
	}
}

// ensureClientCapacity 在并发上调时扩容连接池。
func (e *Executor) ensureClientCapacity(target int) {
	current := e.client.Load()
	if current == nil {
		return
	}
	transport := underlyingTransport(current.Transport)
	if transport == nil {
		return
	}
	want := target * 2
	if transport.MaxIdleConnsPerHost >= want {
		return
	}
	e.mu.Lock()
	timeout := e.requestTimeout
	e.mu.Unlock()
	e.client.Store(newHTTPClient(maxInt(target, 1), timeout))
}

// maxInt 返回两数中的较大者。
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
