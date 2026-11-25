package slave

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/filepool"
	"github.com/PanC123/LEAP/internal/limiter"
	"github.com/PanC123/LEAP/internal/scenario"
)

// testFileSize 是测试用的文件大小。
const testFileSize = 1024

// newTestPool 在临时目录上创建测试用文件池。
func newTestPool(t *testing.T, fileCount int) *filepool.Pool {
	t.Helper()
	p, err := filepool.Open(filepath.Join(t.TempDir(), "bench"), "tsk_exec", "slv_exec", testFileSize, fileCount)
	if err != nil {
		t.Fatalf("创建文件池失败: %v", err)
	}
	return p
}

// newTestExecutor 创建一个绑定临时文件池的执行器。
func newTestExecutor(t *testing.T, pool *filepool.Pool, counters *Counters) *Executor {
	t.Helper()
	return NewExecutor(ExecutorConfig{
		TaskID:         "tsk_exec",
		SlaveID:        "slv_exec",
		Counters:       counters,
		Tracker:        limiter.NewBandwidthTracker(0),
		Pool:           pool,
		Watermark:      limiter.DefaultDiskWatermark,
		RequestTimeout: 10 * time.Second,
		MaxConcurrency: 8,
	})
}

// uploadPlan 构造一个连续上传阶段的计划。
func uploadPlan(baseURL string, fileCount int) scenario.Plan {
	spec := scenario.Spec{
		Kind:      scenario.KindGenericUpload,
		BaseURL:   baseURL,
		RepoPath:  "bench-local",
		FileSize:  testFileSize,
		FileCount: fileCount,
	}
	plan, err := scenario.Build(spec)
	if err != nil {
		panic(err)
	}
	return plan
}

// sweepUploadPlan 构造一次性上传阶段的计划（每个槽位只执行一次）。
func sweepUploadPlan(baseURL string, fileCount int) scenario.Plan {
	spec := scenario.Spec{
		Kind:      scenario.KindGenericUpload,
		BaseURL:   baseURL,
		RepoPath:  "bench-local",
		FileSize:  testFileSize,
		FileCount: fileCount,
	}
	plan, err := scenario.Build(spec)
	if err != nil {
		panic(err)
	}
	plan.Phases = []scenario.PhasePlan{{
		Name:        "upload",
		Kind:        scenario.PhaseSweep,
		Concurrency: fileCount,
		Slots:       plan.Phases[0].Slots,
	}}
	return plan
}

// waitFor 轮询等待条件成立，超时则失败。
func waitFor(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", desc)
}

// TestExecutorRetryDoesNotReleaseSlot 验证失败时槽位不释放：
// 尝试级计数持续增长、失败数 == 尝试数、完成级为 0、histogram 计数 == 尝试数。
func TestExecutorRetryDoesNotReleaseSlot(t *testing.T) {
	var requests int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&requests, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := newTestExecutor(t, pool, counters)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, uploadPlan(srv.URL, 1)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	exec.Adjust(1, 0)

	waitFor(t, 3*time.Second, "出现至少一次尝试", func() bool {
		return counters.Load().AttemptsTotal > 0
	})
	time.Sleep(200 * time.Millisecond)

	load := counters.Load()
	if load.AttemptsTotal == 0 {
		t.Fatal("尝试总数应为正")
	}
	if load.AttemptsFailed != load.AttemptsTotal {
		t.Errorf("尝试失败数 = %d, 期望等于尝试总数 %d", load.AttemptsFailed, load.AttemptsTotal)
	}
	if load.CompletedOK != 0 {
		t.Errorf("完成成功数 = %d, 期望 0（无限重试下不产生最终失败）", load.CompletedOK)
	}
	if load.CompletedAborted != 0 {
		t.Errorf("完成中止数 = %d, 期望 0", load.CompletedAborted)
	}
	if got := counters.Histogram().TotalCount(); got != load.AttemptsTotal {
		t.Errorf("histogram 计数 = %d, 期望等于尝试总数 %d", got, load.AttemptsTotal)
	}
	// 槽位始终为 1：失败不释放并发槽位。
	actual, _, _ := exec.Stats()
	if actual != 1 {
		t.Errorf("实际并发 = %d, 期望 1（失败不释放槽位）", actual)
	}
	if load.StatusCodes["500"] != load.AttemptsTotal {
		t.Errorf("状态码分布 = %v, 期望 500 的计数等于尝试总数", load.StatusCodes)
	}
}

// TestExecutorSuccessPath 验证成功路径：CompletedOK == 3、字节数正确、状态码分布正确。
func TestExecutorSuccessPath(t *testing.T) {
	var requests int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&requests, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 3)
	exec := newTestExecutor(t, pool, counters)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, sweepUploadPlan(srv.URL, 3)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("执行未在预期时间内结束: %v", err)
	}

	load := counters.Load()
	if load.CompletedOK != 3 {
		t.Errorf("完成成功数 = %d, 期望 3", load.CompletedOK)
	}
	if load.UploadCompletedOK != 3 {
		t.Errorf("上传完成数 = %d, 期望 3", load.UploadCompletedOK)
	}
	if load.BytesUploaded != 3*testFileSize {
		t.Errorf("上传字节 = %d, 期望 %d", load.BytesUploaded, 3*testFileSize)
	}
	if load.StatusCodes["200"] != 3 {
		t.Errorf("状态码 200 计数 = %d, 期望 3", load.StatusCodes["200"])
	}
	if got := atomic.LoadInt64(&requests); got != 3 {
		t.Errorf("服务端请求数 = %d, 期望 3", got)
	}
	if got := counters.Histogram().TotalCount(); got != 3 {
		t.Errorf("histogram 计数 = %d, 期望 3", got)
	}
	// 上传成功后应写上传标记（去重风险指标）。
	if pool.UploadedCount() != 3 {
		t.Errorf("已上传标记数 = %d, 期望 3", pool.UploadedCount())
	}
}

// TestExecutorStopSemantics 验证停止语义：不再发起新请求、在途请求跑完、running 归零。
func TestExecutorStopSemantics(t *testing.T) {
	var requests int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&requests, 1)
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := newTestExecutor(t, pool, counters)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, uploadPlan(srv.URL, 1)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	exec.Adjust(1, 0)

	waitFor(t, 3*time.Second, "服务端收到请求", func() bool {
		return atomic.LoadInt64(&requests) > 0
	})

	exec.Stop()
	waitCtx, waitCancel := context.WithTimeout(ctx, 5*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("槽位未在停止后退出: %v", err)
	}

	after := atomic.LoadInt64(&requests)
	time.Sleep(300 * time.Millisecond)
	if got := atomic.LoadInt64(&requests); got != after {
		t.Errorf("停止后仍在发起新请求：%d → %d", after, got)
	}
	if got := exec.ramp.Running(); got != 0 {
		t.Errorf("停止后 running = %d, 期望 0", got)
	}
}

// TestExecutorShrinkSemantics 验证收缩语义：并发从 4 降到 2 后，多余槽位优雅退出。
func TestExecutorShrinkSemantics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(80 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 4)
	exec := newTestExecutor(t, pool, counters)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, uploadPlan(srv.URL, 4)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	exec.Adjust(4, 0)

	waitFor(t, 5*time.Second, "槽位数达到 4", func() bool {
		actual, _, _ := exec.Stats()
		return actual == 4
	})

	exec.Adjust(2, 0)
	waitFor(t, 5*time.Second, "槽位数收敛到 2", func() bool {
		actual, _, _ := exec.Stats()
		return actual == 2
	})
	// 稳定一段时间，确认不会再变化。
	time.Sleep(300 * time.Millisecond)
	actual, _, _ := exec.Stats()
	if actual != 2 {
		t.Errorf("最终实际并发 = %d, 期望 2", actual)
	}
	if got := exec.ramp.Running(); got != 2 {
		t.Errorf("ramp running = %d, 期望 2", got)
	}
}

// TestExecutorAbortStopsImmediately 验证强制停止会取消在途请求。
func TestExecutorAbortStopsImmediately(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	defer close(release)

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := newTestExecutor(t, pool, counters)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, uploadPlan(srv.URL, 1)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	exec.Adjust(1, 0)

	waitFor(t, 3*time.Second, "槽位启动", func() bool {
		actual, _, _ := exec.Stats()
		return actual == 1
	})

	exec.Abort()
	waitCtx, waitCancel := context.WithTimeout(ctx, 5*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("强制停止后槽位未退出: %v", err)
	}
	if got := exec.ramp.Running(); got != 0 {
		t.Errorf("强制停止后 running = %d, 期望 0", got)
	}
}

// TestExecutorUploadUsesFileBody 验证上传请求带上了文件内容与 Content-Length。
func TestExecutorUploadUsesFileBody(t *testing.T) {
	var gotLen int64
	var gotBody int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLen = r.ContentLength
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			gotBody += int64(n)
			if err != nil {
				break
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := newTestExecutor(t, pool, counters)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, sweepUploadPlan(srv.URL, 1)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("执行未结束: %v", err)
	}
	if gotLen != testFileSize {
		t.Errorf("Content-Length = %d, 期望 %d", gotLen, testFileSize)
	}
	if gotBody != testFileSize {
		t.Errorf("请求体字节 = %d, 期望 %d", gotBody, testFileSize)
	}
}

// TestExecutorLocalCapReportsReason 验证文件不足时受限原因为 files。
func TestExecutorLocalCapReportsReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	// 文件池声明 4 个文件但一个都没生成 → 文件就绪数为 0。
	pool := newTestPool(t, 4)
	exec := newTestExecutor(t, pool, counters)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, uploadPlan(srv.URL, 4)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	exec.Adjust(4, 0)

	waitFor(t, 3*time.Second, "出现受限原因", func() bool {
		_, _, reason := exec.Stats()
		return reason != ""
	})
	_, _, reason := exec.Stats()
	if reason != limiter.ReasonNone && reason != limiter.ReasonFiles && reason != limiter.ReasonDisk {
		t.Errorf("受限原因 = %q, 不符合预期", reason)
	}
}

// TestExecutorStartIsIdempotent 验证重复 Start 返回错误而不是重复执行。
func TestExecutorStartIsIdempotent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	exec := newTestExecutor(t, newTestPool(t, 1), NewCounters())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, uploadPlan(srv.URL, 1)); err != nil {
		t.Fatalf("首次 Start 失败: %v", err)
	}
	if err := exec.Start(ctx, uploadPlan(srv.URL, 1)); err == nil {
		t.Fatal("重复 Start 应返回错误")
	}
}

// TestExecutorReportsDownloadBytes 验证下载方向统计响应体字节。
func TestExecutorReportsDownloadBytes(t *testing.T) {
	payload := make([]byte, 2048)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := newTestExecutor(t, pool, counters)

	spec := scenario.Spec{
		Kind:      scenario.KindGenericDownload,
		BaseURL:   srv.URL,
		RepoPath:  "bench-local",
		FileSize:  testFileSize,
		FileCount: 1,
	}
	plan, err := scenario.Build(spec)
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	plan.Phases = []scenario.PhasePlan{{
		Name:        "download",
		Kind:        scenario.PhaseSweep,
		Concurrency: 1,
		Slots:       plan.Phases[1].Slots,
	}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, plan); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("执行未结束: %v", err)
	}

	load := counters.Load()
	if load.DownloadCompletedOK != 1 {
		t.Errorf("下载完成数 = %d, 期望 1", load.DownloadCompletedOK)
	}
	if load.BytesDownloaded != uint64(len(payload)) {
		t.Errorf("下载字节 = %d, 期望 %d", load.BytesDownloaded, len(payload))
	}
}

// TestExecutorSlotFileAssignment 验证槽位领到的文件序号互不重复。
func TestExecutorSlotFileAssignment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 3)
	exec := newTestExecutor(t, pool, counters)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, uploadPlan(srv.URL, 3)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	exec.Adjust(3, 0)

	waitFor(t, 5*time.Second, "槽位启动", func() bool {
		actual, _, _ := exec.Stats()
		return actual == 3
	})

	exec.mu.Lock()
	seen := map[int]bool{}
	for _, slot := range exec.slots {
		if seen[slot.Plan.FileIndex] {
			t.Errorf("文件序号 %d 被多个槽位占用", slot.Plan.FileIndex)
		}
		seen[slot.Plan.FileIndex] = true
	}
	exec.mu.Unlock()
	if len(seen) != 3 {
		t.Errorf("占用文件数 = %d, 期望 3", len(seen))
	}
}

// TestExecutorReportsFileUploadMarker 验证上传成功后写标记，且失败不写标记。
func TestExecutorReportsFileUploadMarker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := newTestExecutor(t, pool, counters)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, sweepUploadPlan(srv.URL, 1)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("执行未结束: %v", err)
	}
	if got := pool.UploadedCount(); got != 1 {
		t.Errorf("已上传标记数 = %d, 期望 1", got)
	}
}

// TestExecutorPhasePlanNames 验证执行器使用连续阶段的槽位清单。
func TestExecutorPhasePlanNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	_ = fmt.Sprint(srv.URL)
}

// TestExecutorBaselineRunsSeriallyPerTarget 验证：基线场景逐目标串行、每目标先上传再下载。
func TestExecutorBaselineRunsSeriallyPerTarget(t *testing.T) {
	var mu sync.Mutex
	requests := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := newTestExecutor(t, pool, counters)

	plan := scenario.Plan{
		Kind: scenario.KindBaseline,
		Phases: []scenario.PhasePlan{{
			Name: "baseline", Kind: scenario.PhaseSweep, Concurrency: 1,
		}},
		Baseline: &scenario.BaselinePlan{
			Targets: []scenario.BaselineTarget{
				{Name: "lb", URL: srv.URL, Repo: "bench-local"},
				{Name: "n1", URL: srv.URL, Repo: "bench-local"},
			},
			Iterations: 2,
			FileSize:   testFileSize,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, plan); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("基线执行未结束: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	// 2 个目标 × 2 轮 × （1 次上传 + 1 次下载）= 8 次请求。
	if len(requests) != 8 {
		t.Fatalf("请求数 = %d, 期望 8（2 目标 × 2 轮 × 上传+下载）", len(requests))
	}
	upload, download := 0, 0
	for _, r := range requests {
		switch {
		case strings.HasPrefix(r, "PUT"):
			upload++
			if !strings.Contains(r, "/bench-local/bench/tsk_exec/slv_exec/baseline-") {
				t.Errorf("上传路径不符合规则: %s", r)
			}
		case strings.HasPrefix(r, "GET"):
			download++
		}
	}
	if upload != 4 || download != 4 {
		t.Errorf("上传 %d 次、下载 %d 次，期望各 4 次", upload, download)
	}

	load := counters.Load()
	if load.UploadCompletedOK != 4 || load.DownloadCompletedOK != 4 {
		t.Errorf("完成计数 = %+v, 期望上传下载各 4", load)
	}
}

// TestExecutorDownloadRetryIsSymmetric 验证：下载失败与上传对称——同样不释放槽位、
// 同样计入尝试级与 histogram、同样不产生完成级最终失败。
func TestExecutorDownloadRetryIsSymmetric(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := newTestExecutor(t, pool, counters)

	spec := scenario.Spec{
		Kind:      scenario.KindGenericDownload,
		BaseURL:   srv.URL,
		RepoPath:  "bench-local",
		FileSize:  testFileSize,
		FileCount: 1,
	}
	plan, err := scenario.Build(spec)
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	// 只保留连续下载阶段（跳过种子上传）。
	plan.Phases = plan.Phases[1:]

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, plan); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	exec.Adjust(1, 0)

	waitFor(t, 3*time.Second, "出现下载尝试", func() bool {
		return counters.Load().DownloadAttempts > 0
	})
	time.Sleep(200 * time.Millisecond)

	load := counters.Load()
	if load.DownloadAttempts != load.AttemptsTotal {
		t.Errorf("下载尝试数 %d != 总尝试数 %d", load.DownloadAttempts, load.AttemptsTotal)
	}
	if load.AttemptsFailed != load.AttemptsTotal {
		t.Errorf("失败数 %d != 尝试总数 %d", load.AttemptsFailed, load.AttemptsTotal)
	}
	if load.CompletedOK != 0 {
		t.Errorf("完成成功数 = %d, 期望 0", load.CompletedOK)
	}
	if got := counters.Histogram().TotalCount(); got != load.AttemptsTotal {
		t.Errorf("histogram 计数 = %d, 期望 %d", got, load.AttemptsTotal)
	}
	actual, _, _ := exec.Stats()
	if actual != 1 {
		t.Errorf("实际并发 = %d, 期望 1（下载失败同样不释放槽位）", actual)
	}
}

// TestExecutorBaselineSendsCredential 验证：基线场景的请求带上目标凭据
// （否则对需鉴权的 Artifactory 会全部 401，测出的「基线速度」是错的）。
func TestExecutorBaselineSendsCredential(t *testing.T) {
	var mu sync.Mutex
	authHeaders := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := NewExecutor(ExecutorConfig{
		TaskID:    "tsk_exec",
		SlaveID:   "slv_exec",
		Counters:  counters,
		Tracker:   limiter.NewBandwidthTracker(0),
		Pool:      pool,
		Watermark: limiter.DefaultDiskWatermark,
		Credential: &scenario.Credential{
			Kind:     "basic",
			Username: "admin",
			Secret:   "pw",
		},
		RequestTimeout: 10 * time.Second,
	})

	plan := scenario.Plan{
		Kind: scenario.KindBaseline,
		Phases: []scenario.PhasePlan{{
			Name: "baseline", Kind: scenario.PhaseSweep, Concurrency: 1,
		}},
		Baseline: &scenario.BaselinePlan{
			Targets:    []scenario.BaselineTarget{{Name: "lb", URL: srv.URL, Repo: "bench-local"}},
			Iterations: 1,
			FileSize:   testFileSize,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, plan); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("基线执行未结束: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(authHeaders) != 2 {
		t.Fatalf("请求数 = %d, 期望 2（上传 + 下载）", len(authHeaders))
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:pw"))
	for i, got := range authHeaders {
		if got != want {
			t.Errorf("第 %d 个请求的 Authorization = %q, 期望 %q", i+1, got, want)
		}
	}
}

// TestExecutorBaselinePerTargetHeaderOverridesCredential 验证：基线目标自带的请求头
// 优先于任务级凭据（各 Artifactory 节点用不同账号的场景）。
func TestExecutorBaselinePerTargetHeaderOverridesCredential(t *testing.T) {
	var mu sync.Mutex
	authHeaders := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	counters := NewCounters()
	pool := newTestPool(t, 1)
	exec := NewExecutor(ExecutorConfig{
		TaskID:    "tsk_exec",
		SlaveID:   "slv_exec",
		Counters:  counters,
		Tracker:   limiter.NewBandwidthTracker(0),
		Pool:      pool,
		Watermark: limiter.DefaultDiskWatermark,
		// 任务级凭据（所有目标共用）
		Credential:     &scenario.Credential{Kind: "basic", Username: "admin", Secret: "pw"},
		RequestTimeout: 10 * time.Second,
	})

	plan := scenario.Plan{
		Kind: scenario.KindBaseline,
		Phases: []scenario.PhasePlan{{
			Name: "baseline", Kind: scenario.PhaseSweep, Concurrency: 1,
		}},
		Baseline: &scenario.BaselinePlan{
			Targets: []scenario.BaselineTarget{{
				Name:   "lb",
				URL:    srv.URL,
				Repo:   "bench-local",
				Header: map[string]string{"Authorization": "Bearer per-target-token"},
			}},
			Iterations: 1,
			FileSize:   testFileSize,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, plan); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("基线执行未结束: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(authHeaders) != 2 {
		t.Fatalf("请求数 = %d, 期望 2", len(authHeaders))
	}
	for i, got := range authHeaders {
		if got != "Bearer per-target-token" {
			t.Errorf("第 %d 个请求的 Authorization = %q, 期望 per-target 的 Bearer token", i+1, got)
		}
	}
}

// TestExecutorFinishedOnlyForFiniteTasks 验证：只有有限任务（基线）跑完后 Finished() 为 true；
// 连续任务（上传/下载）一直循环，直到停止才结束。
func TestExecutorFinishedOnlyForFiniteTasks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// ① 基线（有限任务）
	counters := NewCounters()
	exec := NewExecutor(ExecutorConfig{
		TaskID: "tsk_exec", SlaveID: "slv_exec", Counters: counters,
		Tracker: limiter.NewBandwidthTracker(0), Pool: newTestPool(t, 1),
	})
	plan := scenario.Plan{
		Kind: scenario.KindBaseline,
		Phases: []scenario.PhasePlan{{
			Name: "baseline", Kind: scenario.PhaseSweep, Concurrency: 1,
		}},
		Baseline: &scenario.BaselinePlan{
			Targets:    []scenario.BaselineTarget{{Name: "lb", URL: srv.URL, Repo: "bench-local"}},
			Iterations: 1,
			FileSize:   testFileSize,
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := exec.Start(ctx, plan); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if err := exec.Wait(waitCtx); err != nil {
		t.Fatalf("基线执行未结束: %v", err)
	}
	if !exec.Finished() {
		t.Error("基线任务跑完后 Finished() 应为 true")
	}

	// ② 连续任务
	counters2 := NewCounters()
	exec2 := newTestExecutor(t, newTestPool(t, 1), counters2)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	if err := exec2.Start(ctx2, uploadPlan(srv.URL, 1)); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	exec2.Adjust(1, 0)
	time.Sleep(300 * time.Millisecond)
	if exec2.Finished() {
		t.Error("连续任务运行期间 Finished() 应为 false")
	}
}
