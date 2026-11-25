package master

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/protocol"
)

// 本文件是主理人的**独立**验收测试，不复用实现方的测试代码与断言。
//
// 实现方（寇豆码）验证的是：monitor 不拿配额、不收指令、OS 指标不入压测统计。
// 本文件从**不同角度**验证：
//   ① monitor 与 worker 同时在线时，worker 拿到的是全部配额（不是各分一半）
//   ② monitor 的 OS 指标确实被采集到（不只是"没污染压测统计"）
//   ③ monitor 恶意上报 load 数据时，master 汇总仍不被污染
//   ④ slave 列表接口要能区分 role（前端靠这个显示角色徽章）

// registerRole 注册一个指定角色的 slave 并返回其凭据。
func registerRole(t *testing.T, m *Master, srv *httptest.Server, role string) protocol.RegisterResponse {
	t.Helper()
	bootstrap, err := m.Store().EnsureBootstrapToken()
	if err != nil {
		t.Fatalf("取引导码失败: %v", err)
	}
	var resp protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "host-" + role, Role: role}, &resp)
	return resp
}

// MI1 monitor 不参与配额分配，worker 拿 100%（而非各分一半）。
func TestIndependent_MonitorExcludedFromQuotaSplit(t *testing.T) {
	m, srv := newTestMaster(t, true)
	worker := registerRole(t, m, srv, "worker")
	monitor := registerRole(t, m, srv, "monitor")

	taskID, err := m.Tasks().Create(TaskSpec{
		Name: "t", Kind: "generic_upload", TargetConcurrency: 100, RampSeconds: 30,
		Scenario: protocol.ScenarioSpec{Kind: "generic_upload", BaseURL: "http://x", FileCount: 2, FileSize: 1024},
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := m.Tasks().Start(taskID); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}

	rtW, _ := m.Registry().Get(worker.SlaveID)
	rtM, _ := m.Registry().Get(monitor.SlaveID)

	if rtM.Quota != 0 {
		t.Errorf("monitor 配额 = %d，期望 0", rtM.Quota)
	}
	if rtW.Quota != 100 {
		t.Errorf("worker 配额 = %d，期望 100（monitor 不参与分配，不应各分一半）", rtW.Quota)
	}
	t.Logf("worker quota=%d, monitor quota=%d ✓", rtW.Quota, rtM.Quota)
}

// MI2 monitor 的 OS 指标确实被采集（不只是没污染压测统计）。
func TestIndependent_MonitorOSMetricsAreActuallyCollected(t *testing.T) {
	m, srv := newTestMaster(t, true)
	monitor := registerRole(t, m, srv, "monitor")

	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+monitor.SlaveID+"/report", monitor.Token,
		protocol.ReportRequest{
			SlaveID: monitor.SlaveID,
			Seq:     1,
			OS: &metrics.OSMetrics{
				CPUPercent:    37.5,
				MemTotalBytes: 8 << 30,
				MemUsedBytes:  2 << 30,
				NetRxBps:      1024,
				NetTxBps:      2048,
			},
		}, nil)

	rt, ok := m.Registry().Get(monitor.SlaveID)
	if !ok {
		t.Fatal("monitor 未在注册表中")
	}
	if rt.OS.CPUPercent != 37.5 {
		t.Errorf("monitor OS.cpu_percent = %v，期望 37.5（OS 指标未被采集）", rt.OS.CPUPercent)
	}
	if rt.OS.NetTxBps != 2048 {
		t.Errorf("monitor OS.net_tx_bps = %v，期望 2048", rt.OS.NetTxBps)
	}
	t.Logf("monitor OS 指标已采集: cpu=%.1f%% tx=%.0fB/s ✓", rt.OS.CPUPercent, rt.OS.NetTxBps)
}

// MI3 monitor 恶意上报 load 数据时，master 汇总仍不被污染。
func TestIndependent_MonitorCannotInflateSummaryCounters(t *testing.T) {
	m, srv := newTestMaster(t, true)
	monitor := registerRole(t, m, srv, "monitor")

	taskID, err := m.Tasks().Create(TaskSpec{
		Name: "t", Kind: "generic_upload", TargetConcurrency: 50, RampSeconds: 10,
		Scenario: protocol.ScenarioSpec{Kind: "generic_upload", BaseURL: "http://x", FileCount: 2, FileSize: 1024},
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := m.Tasks().Start(taskID); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}

	// monitor 恶意上报 load（模拟异常：monitor 误配成了 worker 角色逻辑）
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+monitor.SlaveID+"/report", monitor.Token,
		protocol.ReportRequest{
			SlaveID: monitor.SlaveID,
			Seq:     1,
			Load: &metrics.LoadMetrics{
				AttemptsTotal:     999,
				CompletedOK:       999,
				BytesUploaded:     999999,
				ConcurrencyActual: 99,
			},
			OS: &metrics.OSMetrics{CPUPercent: 10},
		}, nil)

	// 走完完整流程：停止 → 汇总落库 → 读回（这才是用户最终看到的汇总）
	if err := m.Tasks().Stop(taskID); err != nil {
		t.Fatalf("停止任务失败: %v", err)
	}
	if err := m.Tasks().Finalize(taskID); err != nil {
		t.Fatalf("汇总任务失败: %v", err)
	}
	sum, err := m.Store().GetTaskSummary(taskID)
	if err != nil {
		t.Fatalf("读取汇总失败: %v", err)
	}
	if sum.AttemptsTotal != 0 {
		t.Errorf("汇总 attempts_total = %d，期望 0（monitor 的 load 不应计入）", sum.AttemptsTotal)
	}
	if sum.CompletedOK != 0 {
		t.Errorf("汇总 completed_ok = %d，期望 0", sum.CompletedOK)
	}
	if sum.BytesUploaded != 0 {
		t.Errorf("汇总 bytes_uploaded = %d，期望 0", sum.BytesUploaded)
	}
	t.Logf("汇总压测计数全零 ✓ (attempts=%d completed=%d bytes=%d)",
		sum.AttemptsTotal, sum.CompletedOK, sum.BytesUploaded)
}

// MI4 slave 列表接口要能区分 role（前端靠这个显示角色徽章）。
func TestIndependent_SlaveListExposesRole(t *testing.T) {
	m, srv := newTestMaster(t, true)
	registerRole(t, m, srv, "worker")
	registerRole(t, m, srv, "monitor")

	cookie := browserSession(t, m, srv)
	// /slaves 是 GET 路由（postBrowserJSON 发的是 POST，会落到 SPA 兜底）
	req, err := http.NewRequest(http.MethodGet, srv.URL+protocol.APIPrefix+"/slaves", nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	req.AddCookie(cookie)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("slave 列表状态码 = %d，期望 200", resp.StatusCode)
	}
	var rows []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("slave 列表条数 = %d，期望 2", len(rows))
	}
	roles := map[string]bool{}
	for _, r := range rows {
		v, ok := r["role"]
		if !ok {
			t.Fatalf("slave 列表缺少 role 字段: %v", r)
		}
		s, _ := v.(string)
		roles[s] = true
	}
	if !roles["worker"] || !roles["monitor"] {
		t.Errorf("slave 列表的 role 未正确区分: %v", roles)
	}
	t.Logf("slave 列表 role 字段正确: %v", roles)
}
