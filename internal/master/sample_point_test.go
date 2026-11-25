package master

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/protocol"
)

// 本文件验证两个采样点缺陷的修复：
//   ① 采样点的延迟分位（p50/p95/p99）此前恒为 0；
//   ② 采样点的 slave_id 此前恒为空串，导致 monitor 的零值点与 worker 的
//      压测点交错落在同一条时间轴上，前端回放曲线呈 0/N 锯齿状。

// sampleLatencyDelta 构造一个包含 n 条记录的 histogram 差量（毫秒级递增）。
func sampleLatencyDelta(t *testing.T, n int) *protocol.LatencyDelta {
	t.Helper()
	h := metrics.NewHistogram()
	for i := 0; i < n; i++ {
		h.Record(int64(1000 + i*10))
	}
	encoded, count, err := h.Delta()
	if err != nil {
		t.Fatalf("生成延迟差量失败: %v", err)
	}
	if count == 0 {
		t.Fatal("生成延迟差量失败")
	}
	return &protocol.LatencyDelta{B64: encoded, Count: count}
}

// registerTrusted 注册一个 trusted slave。
func registerTrusted(t *testing.T, m *Master, srv *httptest.Server, hostname, role string) protocol.RegisterResponse {
	t.Helper()
	bootstrap, err := m.Store().EnsureBootstrapToken()
	if err != nil {
		t.Fatalf("取引导码失败: %v", err)
	}
	var resp protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: hostname, Role: role}, &resp)
	return resp
}

// TestSamplePointsCarryLatencyPercentiles 验证：采样点带上该 slave 的延迟分位。
func TestSamplePointsCarryLatencyPercentiles(t *testing.T) {
	m, srv := newTestMaster(t, true)
	worker := registerTrusted(t, m, srv, "node1", "worker")

	// 上报两拍带延迟差量的数据
	for seq := 1; seq <= 2; seq++ {
		postJSON(t, srv, protocol.APIPrefix+"/slaves/"+worker.SlaveID+"/report", worker.Token,
			protocol.ReportRequest{
				SlaveID: worker.SlaveID,
				Seq:     uint64(seq),
				TaskID:  "tsk_lat",
				Latency: sampleLatencyDelta(t, 10),
				Load:    &metrics.LoadMetrics{AttemptsTotal: uint64(seq)},
			}, nil)
	}

	points := m.agg.Series("tsk_lat", worker.SlaveID, time.Time{})
	if len(points) == 0 {
		t.Fatal("没有采样点")
	}
	last := points[len(points)-1]
	if last.P50Ms <= 0 || last.P95Ms <= 0 || last.P99Ms <= 0 {
		t.Fatalf("采样点延迟分位应非 0，实际 p50=%v p95=%v p99=%v",
			last.P50Ms, last.P95Ms, last.P99Ms)
	}
	// 分位应与该 slave 的 histogram 快照一致
	snap := m.agg.SlaveLatency(worker.SlaveID)
	if last.P95Ms != snap.P95 {
		t.Errorf("采样点 p95=%v 与 histogram 快照 p95=%v 不一致", last.P95Ms, snap.P95)
	}
	global := m.agg.GlobalLatency()
	if last.GlobalP95Ms != global.P95 {
		t.Errorf("采样点全局 p95=%v 与全局 histogram 快照 p95=%v 不一致",
			last.GlobalP95Ms, global.P95)
	}
	t.Logf("采样点分位: p50=%.1f p95=%.1f p99=%.1f（全局 p95=%.1f）✓",
		last.P50Ms, last.P95Ms, last.P99Ms, last.GlobalP95Ms)
}

// TestSamplePointsCarrySlaveID 验证：采样点带上上报者的 slave_id。
func TestSamplePointsCarrySlaveID(t *testing.T) {
	m, srv := newTestMaster(t, true)
	worker := registerTrusted(t, m, srv, "node-w", "worker")
	monitor := registerTrusted(t, m, srv, "node-m", "monitor")

	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+worker.SlaveID+"/report", worker.Token,
		protocol.ReportRequest{
			SlaveID: worker.SlaveID, Seq: 1, TaskID: "tsk_ids",
			Latency: sampleLatencyDelta(t, 5),
			Load:    &metrics.LoadMetrics{AttemptsTotal: 1},
		}, nil)
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+monitor.SlaveID+"/report", monitor.Token,
		protocol.ReportRequest{
			SlaveID: monitor.SlaveID, Seq: 1, TaskID: "tsk_ids",
			OS: &metrics.OSMetrics{CPUPercent: 12.5},
		}, nil)

	wPoints := m.agg.Series("tsk_ids", worker.SlaveID, time.Time{})
	if len(wPoints) == 0 {
		t.Fatal("worker 没有采样点")
	}
	if got := wPoints[0].SlaveID; got != worker.SlaveID {
		t.Errorf("worker 采样点 slave_id = %q，期望 %q", got, worker.SlaveID)
	}

	mPoints := m.agg.Series("tsk_ids", monitor.SlaveID, time.Time{})
	if len(mPoints) == 0 {
		t.Fatal("monitor 没有采样点")
	}
	if got := mPoints[0].SlaveID; got != monitor.SlaveID {
		t.Errorf("monitor 采样点 slave_id = %q，期望 %q", got, monitor.SlaveID)
	}
	t.Logf("采样点 slave_id: worker=%s monitor=%s ✓", wPoints[0].SlaveID, mPoints[0].SlaveID)
}

// TestMonitorSamplePointsHaveNoLatencyPercentiles 验证：monitor 的采样点没有分位。
//
// monitor 不压测、从不向 perHist 合并延迟差量，其分位必须是 0 ——
// 前端正是靠这一点把 monitor 的零值点从压测曲线上剔除。
func TestMonitorSamplePointsHaveNoLatencyPercentiles(t *testing.T) {
	m, srv := newTestMaster(t, true)
	monitor := registerTrusted(t, m, srv, "node-mon", "monitor")

	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+monitor.SlaveID+"/report", monitor.Token,
		protocol.ReportRequest{
			SlaveID: monitor.SlaveID, Seq: 1, TaskID: "tsk_mon",
			OS: &metrics.OSMetrics{CPUPercent: 30},
		}, nil)

	points := m.agg.Series("tsk_mon", monitor.SlaveID, time.Time{})
	if len(points) == 0 {
		t.Fatal("monitor 没有采样点")
	}
	p := points[0]
	if p.P50Ms != 0 || p.P95Ms != 0 || p.P99Ms != 0 {
		t.Errorf("monitor 采样点分位应为 0，实际 p50=%v p95=%v p99=%v", p.P50Ms, p.P95Ms, p.P99Ms)
	}
	// 压测侧字段也应为 0（monitor 不压测）
	if p.Actual != 0 || p.Target != 0 {
		t.Errorf("monitor 采样点的压测字段应为 0，实际 actual=%d target=%d", p.Actual, p.Target)
	}
	t.Log("monitor 采样点分位与压测字段均为 0 ✓")
}

// TestFlushedSamplesKeepSlaveID 验证：落库时 slave_id 不被写成空串。
func TestFlushedSamplesKeepSlaveID(t *testing.T) {
	m, srv := newTestMaster(t, true)
	worker := registerTrusted(t, m, srv, "node-f", "worker")

	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+worker.SlaveID+"/report", worker.Token,
		protocol.ReportRequest{
			SlaveID: worker.SlaveID, Seq: 1, TaskID: "tsk_flush_id",
			Latency: sampleLatencyDelta(t, 5),
			Load:    &metrics.LoadMetrics{AttemptsTotal: 1},
		}, nil)

	m.flushSamples()

	rows, err := m.Store().ListSamples("tsk_flush_id", "", time.Time{}, 100)
	if err != nil {
		t.Fatalf("读取采样点失败: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("没有落库的采样点")
	}
	for _, r := range rows {
		if r.SlaveID != worker.SlaveID {
			t.Errorf("落库的采样点 slave_id = %q，期望 %q", r.SlaveID, worker.SlaveID)
		}
		if r.P95Ms <= 0 {
			t.Errorf("落库的采样点 p95 = %v，期望 > 0", r.P95Ms)
		}
		if r.GlobalP95Ms <= 0 {
			t.Errorf("落库的采样点全局 p95 = %v，期望 > 0", r.GlobalP95Ms)
		}
	}
	t.Logf("落库采样点 slave_id=%s p95=%.1f ✓", rows[0].SlaveID, rows[0].P95Ms)
}
