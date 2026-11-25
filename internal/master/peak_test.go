package master

import (
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/protocol"
)

// TestPeakConcurrencyIsGlobalSum 验证峰值并发是**各 slave 求和**后的峰值。
//
// 旧实现直接取单个 slave 的 actual：9 个 slave 各跑 10 并发时，
// 峰值会显示 10 而非 90 —— 与实际总并发差一个数量级。
func TestPeakConcurrencyIsGlobalSum(t *testing.T) {
	a := NewAggregator(nil)

	ts := time.Now().UTC()
	// 3 个 slave 各上报 actual=10。
	for _, id := range []string{"slv_a", "slv_b", "slv_c"} {
		a.Ingest(protocol.ReportRequest{
			SlaveID:   id,
			TaskID:    "tsk_p",
			Timestamp: ts,
			Load:      &metrics.LoadMetrics{ConcurrencyActual: 10},
		})
	}

	peak := a.PeakConcurrency("tsk_p")
	if peak != 30 {
		t.Errorf("峰值并发 = %d, 期望 30（3 个 slave 各 10 的总和）", peak)
	}
}

// TestPeakConcurrencyTracksSumIncrease 验证：某个 slave 提高并发后，
// 峰值随之更新（而不是停在第一次上报的值）。
func TestPeakConcurrencyTracksSumIncrease(t *testing.T) {
	a := NewAggregator(nil)

	ts := time.Now().UTC()
	a.Ingest(protocol.ReportRequest{
		SlaveID: "slv_a", TaskID: "tsk_q", Timestamp: ts,
		Load: &metrics.LoadMetrics{ConcurrencyActual: 5},
	})
	if peak := a.PeakConcurrency("tsk_q"); peak != 5 {
		t.Errorf("首次峰值 = %d, 期望 5", peak)
	}

	// 同一 slave 提高到 20。
	a.Ingest(protocol.ReportRequest{
		SlaveID: "slv_a", TaskID: "tsk_q", Timestamp: ts.Add(time.Second),
		Load: &metrics.LoadMetrics{ConcurrencyActual: 20},
	})
	if peak := a.PeakConcurrency("tsk_q"); peak != 20 {
		t.Errorf("提高后峰值 = %d, 期望 20", peak)
	}
}
