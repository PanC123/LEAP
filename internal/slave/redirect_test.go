package slave

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/filepool"
	"github.com/PanC123/LEAP/internal/limiter"
	"github.com/PanC123/LEAP/internal/scenario"
)

// TestRedirectBucketedSeparately 验证 302→200 的重定向链：
//   - 主 histogram 只记 1 次整链尝试（attempts_total=1，口径不变）；
//   - redirect histogram 单独记 1 次 302 跳；
//   - status_codes 同时含 302 与 200；
//   - Go 默认跨域剥离 Authorization 的语义未被包装 transport 破坏。
func TestRedirectBucketedSeparately(t *testing.T) {
	var gotAuthOnFinal string
	// 目标服务器（模拟对象存储）：返回 200，并记录收到的 Authorization。
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthOnFinal = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("object-data"))
	}))
	defer target.Close()

	// 源服务器：返回 302 指向目标服务器。
	// 用 localhost 而非 127.0.0.1 制造真正的跨域（Go 按 host 名判断，端口不同不算跨域），
	// 以验证包装 transport 后 Go 默认的「跨域剥离 Authorization」语义未被破坏。
	crossHostURL := strings.Replace(target.URL, "127.0.0.1", "localhost", 1)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", crossHostURL+"/object")
		w.WriteHeader(http.StatusFound)
	}))
	defer origin.Close()

	pool, err := filepool.Open(t.TempDir()+"/pool", "tsk_r", "slv_r", 1024, 1)
	if err != nil {
		t.Fatalf("创建文件池失败: %v", err)
	}
	counters := NewCounters()
	exec := NewExecutor(ExecutorConfig{
		TaskID:         "tsk_r",
		SlaveID:        "slv_r",
		Counters:       counters,
		Tracker:        limiter.NewBandwidthTracker(0),
		Pool:           pool,
		Watermark:      limiter.DefaultDiskWatermark,
		RequestTimeout: 5 * time.Second,
		MaxConcurrency: 2,
	})

	slot := &Slot{
		ID:   0,
		Done: make(chan struct{}),
		Plan: scenario.SlotPlan{
			Index: 0, Direction: scenario.DirectionDownload, FileIndex: 0,
			Request: scenario.Request{
				Method: http.MethodGet,
				URL:    origin.URL + "/download",
				Header: map[string]string{"Authorization": "Basic secret-token"},
			},
		},
	}

	status, nbytes, _, _, _, err := exec.do(context.Background(), slot)
	if err != nil {
		t.Fatalf("do 失败: %v", err)
	}
	if status != http.StatusOK {
		t.Errorf("最终状态码 = %d, 期望 200", status)
	}
	if nbytes != int64(len("object-data")) {
		t.Errorf("下载字节 = %d, 期望 %d", nbytes, len("object-data"))
	}

	// 主 histogram 不在这里记（由 execRequest 负责），这里只检查 redirect 分桶。
	if gotAuthOnFinal != "" {
		t.Errorf("跨域重定向后 Authorization 应被剥离，实际 = %q", gotAuthOnFinal)
	}

	// 模拟 execRequest 的主统计（验证两个桶各自独立）。
	counters.RecordAttempt(scenario.DirectionDownload, 20*time.Millisecond, status, nil)
	load := counters.Load()
	if load.AttemptsTotal != 1 {
		t.Errorf("attempts_total = %d, 期望 1", load.AttemptsTotal)
	}
	if load.StatusCodes["302"] != 1 || load.StatusCodes["200"] != 1 {
		t.Errorf("status_codes = %v, 期望含 302:1 与 200:1", load.StatusCodes)
	}
	if load.AttemptsFailed != 0 {
		t.Errorf("attempts_failed = %d, 期望 0（302 不算失败）", load.AttemptsFailed)
	}
	if counters.hist.TotalCount() != 1 {
		t.Errorf("主 histogram count = %d, 期望 1", counters.hist.TotalCount())
	}
	if counters.redirectHist.TotalCount() != 1 {
		t.Errorf("redirect histogram count = %d, 期望 1", counters.redirectHist.TotalCount())
	}
	if counters.redirectCount != 1 {
		t.Errorf("redirectCount = %d, 期望 1", counters.redirectCount)
	}

	delta, err := counters.RedirectLatencyDelta()
	if err != nil {
		t.Fatalf("RedirectLatencyDelta 失败: %v", err)
	}
	if delta == nil || delta.Count != 1 {
		t.Errorf("redirect delta = %+v, 期望 count=1", delta)
	}
}
