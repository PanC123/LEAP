package slave

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/PanC123/LEAP/internal/scenario"
)

// TestMavenAttemptRecordsFailureAndContinues 验证 Maven 单次尝试不重试：
// 失败请求只计一次，下一次请求仍会执行。
func TestMavenAttemptRecordsFailureAndContinues(t *testing.T) {
	var okHits, failHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fail":
			failHits.Add(1)
			http.Error(w, "boom", http.StatusInternalServerError)
		case "/ok":
			okHits.Add(1)
			_, _ = w.Write([]byte("hello"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	counters := NewCounters()
	exec := NewExecutor(ExecutorConfig{TaskID: "tsk_m", SlaveID: "slv_m", Counters: counters, MaxConcurrency: 1})
	slot := &Slot{ID: 0, Plan: scenario.SlotPlan{Direction: scenario.DirectionDownload}, Done: make(chan struct{})}
	exec.execMavenAttempt(context.Background(), slot, scenario.MavenRequest{Method: "GET", URL: srv.URL + "/fail"})
	exec.execMavenAttempt(context.Background(), slot, scenario.MavenRequest{Method: "GET", URL: srv.URL + "/ok"})

	if failHits.Load() != 1 || okHits.Load() != 1 {
		t.Errorf("请求次数 fail=%d ok=%d, 期望各 1（失败不能重试）", failHits.Load(), okHits.Load())
	}
	load := counters.Load()
	if load.AttemptsTotal != 2 || load.AttemptsFailed != 1 || load.CompletedOK != 1 {
		t.Errorf("计数 attempts=%d failed=%d ok=%d", load.AttemptsTotal, load.AttemptsFailed, load.CompletedOK)
	}
}
