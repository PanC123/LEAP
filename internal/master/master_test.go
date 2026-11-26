package master

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/storage"
)

// newTestMaster 创建一个测试用 master。
func newTestMaster(t *testing.T, trustFirst bool) (*Master, *httptest.Server) {
	t.Helper()
	m, err := New(Config{
		DataDir:    filepath.Join(t.TempDir(), "data"),
		Listen:     "127.0.0.1:0",
		TrustFirst: trustFirst,
	})
	if err != nil {
		t.Fatalf("创建 master 失败: %v", err)
	}
	t.Cleanup(m.Close)

	srv := httptest.NewServer(m.Handler())
	t.Cleanup(srv.Close)
	return m, srv
}

// postJSON 向测试服务器发送 JSON 请求。
func postJSON(t *testing.T, srv *httptest.Server, path, token string, in any, out any) int {
	t.Helper()
	var body []byte
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatalf("序列化失败: %v", err)
		}
		body = raw
	}
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
	}
	return resp.StatusCode
}

// browserSession 登录并返回会话 Cookie（浏览器侧 API 需要会话）。
func browserSession(t *testing.T, m *Master, srv *httptest.Server) *http.Cookie {
	t.Helper()
	const password = "test-password"
	if err := m.Store().SetPassword(password); err != nil {
		t.Fatalf("设置管理密码失败: %v", err)
	}
	resp, err := srv.Client().Post(srv.URL+protocol.APIPrefix+"/auth/login", "application/json",
		bytes.NewReader([]byte(`{"password":"`+password+`"}`)))
	if err != nil {
		t.Fatalf("登录请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登录状态码 = %d, 期望 200", resp.StatusCode)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "afb_session" {
			return c
		}
	}
	t.Fatal("登录响应缺少会话 Cookie")
	return nil
}

// postBrowserJSON 以会话 Cookie 调用浏览器侧 API。
func postBrowserJSON(t *testing.T, srv *httptest.Server, cookie *http.Cookie, path string, in any, out any) int {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
	}
	return resp.StatusCode
}

// getBrowserJSON 以会话 Cookie 调用浏览器侧 GET API。
func getBrowserJSON(t *testing.T, srv *httptest.Server, cookie *http.Cookie, path string, out any) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	req.AddCookie(cookie)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
	}
	return resp.StatusCode
}

// getJSON 向测试服务器发送 GET 请求。
func getJSON(t *testing.T, srv *httptest.Server, path string, out any) int {
	t.Helper()
	resp, err := srv.Client().Get(srv.URL + path)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
	}
	return resp.StatusCode
}

// latencyDelta 构造一个包含 n 条记录的 histogram 差量。
func latencyDelta(t *testing.T, n int) *protocol.LatencyDelta {
	t.Helper()
	h := metrics.NewHistogram()
	for i := 0; i < n; i++ {
		h.Record(int64(1000 * (i%100 + 1)))
	}
	encoded, count, err := h.Delta()
	if err != nil {
		t.Fatalf("生成差量失败: %v", err)
	}
	return &protocol.LatencyDelta{B64: encoded, Count: count}
}

// TestMasterRegisterTrustAndDispatch 验证端到端主流程：
// 引导码注册 → pending → 上报不入聚合 → 信任 → 下发 start 指令。
func TestMasterRegisterTrustAndDispatch(t *testing.T) {
	m, srv := newTestMaster(t, false)

	bootstrap, err := m.Store().EnsureBootstrapToken()
	if err != nil {
		t.Fatalf("读取引导码失败: %v", err)
	}

	var reg protocol.RegisterResponse
	if code := postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", OS: "linux", Role: "worker"}, &reg); code != http.StatusOK {
		t.Fatalf("注册返回状态码 %d, 期望 200", code)
	}
	if reg.SlaveID == "" || reg.Token == "" {
		t.Fatalf("注册响应不完整: %+v", reg)
	}
	if reg.State != string(protocol.SlaveStatePending) {
		t.Errorf("注册状态 = %q, 期望 pending", reg.State)
	}

	// pending slave 的上报被接受，但不进入聚合。
	rep := protocol.ReportRequest{
		SlaveID: reg.SlaveID,
		Seq:     1,
		TaskID:  "tsk_x",
		Load: &metrics.LoadMetrics{
			AttemptsTotal: 10, AttemptsFailed: 1, CompletedOK: 9, ConcurrencyActual: 5,
		},
		Latency: latencyDelta(t, 3),
	}
	var reportResp protocol.ReportResponse
	if code := postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/report", reg.Token, rep, &reportResp); code != http.StatusOK {
		t.Fatalf("上报返回状态码 %d, 期望 200", code)
	}
	if !reportResp.Accepted {
		t.Error("上报应被接受")
	}
	snap := m.Aggregator().Snapshot("tsk_x")
	if len(snap.Slaves) != 0 {
		t.Errorf("pending slave 不应进入聚合快照，实际 %d 个", len(snap.Slaves))
	}
	if snap.AttemptsTotal != 0 {
		t.Errorf("pending slave 的计数不应计入聚合，实际 %d", snap.AttemptsTotal)
	}

	// 信任后再上报即进入聚合。
	if err := m.Registry().Trust(reg.SlaveID); err != nil {
		t.Fatalf("信任失败: %v", err)
	}
	rep.Seq = 2
	if code := postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/report", reg.Token, rep, &reportResp); code != http.StatusOK {
		t.Fatalf("上报返回状态码 %d, 期望 200", code)
	}
	snap = m.Aggregator().Snapshot("tsk_x")
	if len(snap.Slaves) != 1 {
		t.Fatalf("聚合快照 slave 数 = %d, 期望 1", len(snap.Slaves))
	}
	if snap.AttemptsTotal != 10 {
		t.Errorf("聚合尝试总数 = %d, 期望 10", snap.AttemptsTotal)
	}
	if snap.ActualConcurrency != 5 {
		t.Errorf("实际并发 = %d, 期望 5", snap.ActualConcurrency)
	}
	if got := m.Aggregator().GlobalLatency().Count; got != 3 {
		t.Errorf("全局 histogram 计数 = %d, 期望 3", got)
	}

	// 创建任务 → 下发 start 指令。
	taskID, err := m.Tasks().Create(TaskSpec{
		Name:              "并发测试",
		Kind:              "generic_upload",
		TargetConcurrency: 100,
		RampSeconds:       30,
		FileSize:          1024,
		FileCount:         10,
		Scenario: protocol.ScenarioSpec{
			Kind:      "generic_upload",
			BaseURL:   "http://127.0.0.1:8082",
			RepoPath:  "bench-local",
			FileSize:  1024,
			FileCount: 10,
		},
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := m.Tasks().Start(taskID); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}

	var poll protocol.PollResponse
	if code := postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/task/poll", reg.Token,
		protocol.PollRequest{LastVersion: 0, WaitSecs: 1}, &poll); code != http.StatusOK {
		t.Fatalf("轮询返回状态码 %d, 期望 200", code)
	}
	if poll.Command == nil {
		t.Fatal("轮询未返回指令")
	}
	if poll.Command.Type != protocol.CommandStart {
		t.Errorf("指令类型 = %q, 期望 start", poll.Command.Type)
	}
	if poll.Command.Scenario.BaseURL != "http://127.0.0.1:8082" || poll.Command.Scenario.FileCount != 10 {
		t.Errorf("指令场景参数不完整: %+v", poll.Command.Scenario)
	}
	if poll.Command.Target != 100 {
		t.Errorf("指令目标并发 = %d, 期望 100", poll.Command.Target)
	}
}

// TestMasterSetConcurrencyBumpsVersion 验证：调并发后下发 target 指令且版本递增。
func TestMasterSetConcurrencyBumpsVersion(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, err := m.Store().EnsureBootstrapToken()
	if err != nil {
		t.Fatalf("读取引导码失败: %v", err)
	}
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	taskID, err := m.Tasks().Create(TaskSpec{
		Name: "t", Kind: "generic_upload", TargetConcurrency: 50, RampSeconds: 30,
		Scenario: protocol.ScenarioSpec{Kind: "generic_upload", BaseURL: "http://x", FileCount: 5, FileSize: 1024},
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := m.Tasks().Start(taskID); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}

	var poll protocol.PollResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/task/poll", reg.Token,
		protocol.PollRequest{LastVersion: 0, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("未收到 start 指令")
	}
	startVersion := poll.Command.Version

	if err := m.Tasks().SetConcurrency(taskID, 200, 30); err != nil {
		t.Fatalf("调并发失败: %v", err)
	}
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/task/poll", reg.Token,
		protocol.PollRequest{LastVersion: startVersion, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("未收到 target 指令")
	}
	if poll.Command.Type != protocol.CommandTarget {
		t.Errorf("指令类型 = %q, 期望 target", poll.Command.Type)
	}
	if poll.Command.Version <= startVersion {
		t.Errorf("指令版本未递增: %d <= %d", poll.Command.Version, startVersion)
	}
	if poll.Command.Target != 200 {
		t.Errorf("目标并发 = %d, 期望 200", poll.Command.Target)
	}
}

// TestMasterStopAndAck 验证：stop → ack → 任务置 stopped、汇总落库、slaves_confirmed == 1。
func TestMasterStopAndAck(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	taskID, err := m.Tasks().Create(TaskSpec{
		Name: "t", Kind: "generic_upload", TargetConcurrency: 10, RampSeconds: 30,
		Scenario: protocol.ScenarioSpec{Kind: "generic_upload", BaseURL: "http://x", FileCount: 2, FileSize: 1024},
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := m.Tasks().Start(taskID); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}

	// 上报一拍，让汇总有数据。
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/report", reg.Token,
		protocol.ReportRequest{
			SlaveID: reg.SlaveID, Seq: 1, TaskID: taskID,
			Load:    &metrics.LoadMetrics{AttemptsTotal: 100, AttemptsFailed: 5, CompletedOK: 95, BytesUploaded: 1024},
			Latency: latencyDelta(t, 100),
		}, nil)

	if err := m.Tasks().Stop(taskID); err != nil {
		t.Fatalf("停止任务失败: %v", err)
	}

	final := protocol.ReportRequest{
		SlaveID: reg.SlaveID, Seq: 2, TaskID: taskID,
		Load:    &metrics.LoadMetrics{AttemptsTotal: 200, AttemptsFailed: 6, CompletedOK: 194, BytesUploaded: 2048},
		Latency: latencyDelta(t, 100),
	}
	var ackResp protocol.StopAckResponse
	if code := postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/stop/ack", reg.Token,
		protocol.StopAckRequest{Version: 1, TaskID: taskID, Final: &final}, &ackResp); code != http.StatusOK {
		t.Fatalf("stop/ack 返回状态码 %d, 期望 200", code)
	}

	task, ok := m.Tasks().Get(taskID)
	if !ok {
		t.Fatal("任务不存在")
	}
	if task.Status != TaskStatusStopped {
		t.Errorf("任务状态 = %q, 期望 stopped", task.Status)
	}

	summary, err := m.Store().GetTaskSummary(taskID)
	if err != nil {
		t.Fatalf("读取汇总失败: %v", err)
	}
	if summary.SlavesConfirmed != 1 {
		t.Errorf("已确认 slave 数 = %d, 期望 1", summary.SlavesConfirmed)
	}
	if summary.SlavesTimedOut != 0 {
		t.Errorf("超时 slave 数 = %d, 期望 0", summary.SlavesTimedOut)
	}
	if summary.AttemptsTotal != 200 {
		t.Errorf("尝试总数 = %d, 期望 200", summary.AttemptsTotal)
	}
}

// TestMasterStopTimeoutStillSummarizes 验证：slave 不回 ack → 超时后仍生成汇总，
// 且 slaves_timed_out == 1。
func TestMasterStopTimeoutStillSummarizes(t *testing.T) {
	m, srv := newTestMaster(t, true)
	m.Tasks().SetStopTimeout(200 * time.Millisecond)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	taskID, err := m.Tasks().Create(TaskSpec{
		Name: "t", Kind: "generic_upload", TargetConcurrency: 10, RampSeconds: 30,
		Scenario: protocol.ScenarioSpec{Kind: "generic_upload", BaseURL: "http://x", FileCount: 2, FileSize: 1024},
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := m.Tasks().Start(taskID); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/report", reg.Token,
		protocol.ReportRequest{
			SlaveID: reg.SlaveID, Seq: 1, TaskID: taskID,
			Load: &metrics.LoadMetrics{AttemptsTotal: 42, CompletedOK: 42},
		}, nil)

	if err := m.Tasks().Stop(taskID); err != nil {
		t.Fatalf("停止任务失败: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := m.Store().GetTaskSummary(taskID); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	summary, err := m.Store().GetTaskSummary(taskID)
	if err != nil {
		t.Fatalf("超时后应仍生成汇总: %v", err)
	}
	if summary.SlavesTimedOut != 1 {
		t.Errorf("超时 slave 数 = %d, 期望 1", summary.SlavesTimedOut)
	}
	if summary.SlavesConfirmed != 0 {
		t.Errorf("已确认 slave 数 = %d, 期望 0", summary.SlavesConfirmed)
	}
	if summary.AttemptsTotal != 42 {
		t.Errorf("尝试总数 = %d, 期望 42（已上报的最后一拍仍计入汇总）", summary.AttemptsTotal)
	}
}

// TestMasterRevokedSlaveRejected 验证：吊销后该 slave 的上报返回 403 revoked。
func TestMasterRevokedSlaveRejected(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	if err := m.Registry().Revoke(reg.SlaveID); err != nil {
		t.Fatalf("吊销失败: %v", err)
	}
	code := postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/report", reg.Token,
		protocol.ReportRequest{SlaveID: reg.SlaveID, Seq: 1}, nil)
	if code != http.StatusForbidden {
		t.Errorf("吊销后上报状态码 = %d, 期望 403", code)
	}
}

// TestMasterOfflineSlaveKeepsQuota 验证：15s 无上报 → 离线，且其配额不转移给其他 slave。
func TestMasterOfflineSlaveKeepsQuota(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var regA, regB protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "nodeA", Role: "worker"}, &regA)
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "nodeB", Role: "worker"}, &regB)

	// 两个 slave 权重相同，目标 100 → 各 50。
	if err := m.Registry().SetWeight(regA.SlaveID, 1); err != nil {
		t.Fatalf("设置权重失败: %v", err)
	}
	if err := m.Registry().SetWeight(regB.SlaveID, 1); err != nil {
		t.Fatalf("设置权重失败: %v", err)
	}
	m.Sched().SetWeight(regA.SlaveID, 1)
	m.Sched().SetWeight(regB.SlaveID, 1)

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

	rtA, _ := m.Registry().Get(regA.SlaveID)
	rtB, _ := m.Registry().Get(regB.SlaveID)
	if rtA.Quota != 50 || rtB.Quota != 50 {
		t.Fatalf("初始配额 = %d/%d, 期望 50/50", rtA.Quota, rtB.Quota)
	}

	// 让 slaveA 掉线：把它的最后上报时间推到很久以前。
	m.Registry().MarkSeen(regB.SlaveID)
	m.Registry().SetLastSeen(regA.SlaveID, time.Now().Add(-time.Hour))
	m.Registry().RefreshOnline()

	rtA, _ = m.Registry().Get(regA.SlaveID)
	if rtA.Online {
		t.Error("超过离线判定时长的 slave 应为离线")
	}

	// 重新分配：掉线 slave 的配额被冻结，其他 slave 的配额不变。
	if err := m.Tasks().SetConcurrency(taskID, 100, 30); err != nil {
		t.Fatalf("调并发失败: %v", err)
	}
	rtA, _ = m.Registry().Get(regA.SlaveID)
	rtB, _ = m.Registry().Get(regB.SlaveID)
	if rtA.Quota != 50 {
		t.Errorf("掉线 slave 的配额 = %d, 期望冻结为 50", rtA.Quota)
	}
	if rtB.Quota != 50 {
		t.Errorf("其他 slave 的配额 = %d, 期望仍为 50（掉线配额不重分配）", rtB.Quota)
	}
}

// TestMasterCredentialsAreNotLeaked 验证：凭据接口不返回明文与密文。
func TestMasterCredentialsAreNotLeaked(t *testing.T) {
	m, srv := newTestMaster(t, true)

	// 直接写入一条凭据。
	keyring, err := storage.NewKeyring(m.Store())
	if err != nil {
		t.Fatalf("初始化 keyring 失败: %v", err)
	}
	ct, nonce, err := keyring.Encrypt([]byte("test-secret"))
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	now := time.Now().UTC()
	if err := m.Store().UpsertCredential(storage.CredentialRow{
		ID: "cred_1", Name: "bench", Kind: "basic", Username: "admin",
		SecretCT: ct, SecretNonce: nonce, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("写入凭据失败: %v", err)
	}

	if code := getJSON(t, srv, protocol.APIPrefix+"/credentials", nil); code != http.StatusUnauthorized {
		t.Fatalf("未登录访问凭据接口状态码 = %d, 期望 401", code)
	}

	// 登录后访问。
	var loginResp map[string]any
	resp, err := srv.Client().Post(srv.URL+protocol.APIPrefix+"/auth/login", "application/json",
		bytes.NewReader([]byte(`{"password":"wrong"}`)))
	if err != nil {
		t.Fatalf("登录请求失败: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("错误密码登录状态码 = %d, 期望 401", resp.StatusCode)
	}
	_ = loginResp

	// 设置已知密码后登录。
	if err := m.Store().SetPassword("known-password"); err != nil {
		t.Fatalf("设置密码失败: %v", err)
	}
	jar := loginCookie(t, srv, "known-password")

	req, _ := http.NewRequest(http.MethodGet, srv.URL+protocol.APIPrefix+"/credentials", nil)
	req.AddCookie(jar)
	resp2, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp2.Body.Close()
	var raw bytes.Buffer
	if _, err := raw.ReadFrom(resp2.Body); err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	if bytes.Contains(raw.Bytes(), []byte("test-secret")) {
		t.Error("凭据接口泄露了明文")
	}
	if bytes.Contains(raw.Bytes(), ct) {
		t.Error("凭据接口泄露了密文")
	}

}

// TestLogoutClearsSessionCookie 验证注销会下发过期的会话 Cookie。
func TestLogoutClearsSessionCookie(t *testing.T) {
	m, srv := newTestMaster(t, true)
	if err := m.Store().SetPassword("known-password"); err != nil {
		t.Fatalf("设置密码失败: %v", err)
	}
	jar := loginCookie(t, srv, "known-password")

	req, _ := http.NewRequest(http.MethodPost, srv.URL+protocol.APIPrefix+"/auth/logout", nil)
	req.AddCookie(jar)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("注销请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("注销状态码 = %d, 期望 204", resp.StatusCode)
	}
	cleared := false
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "afb_session" {
			cleared = cookie.MaxAge < 0
		}
	}
	if !cleared {
		t.Fatal("注销响应没有清除 afb_session")
	}

	// 没有 Cookie 时不再通过会话校验。
	sessionReq, _ := http.NewRequest(http.MethodGet, srv.URL+protocol.APIPrefix+"/auth/session", nil)
	sessionResp, err := srv.Client().Do(sessionReq)
	if err != nil {
		t.Fatalf("会话检查请求失败: %v", err)
	}
	defer sessionResp.Body.Close()
	if sessionResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无 Cookie 会话状态码 = %d, 期望 401", sessionResp.StatusCode)
	}
}

// loginCookie 登录并返回会话 Cookie。
func loginCookie(t *testing.T, srv *httptest.Server, password string) *http.Cookie {
	t.Helper()
	resp, err := srv.Client().Post(srv.URL+protocol.APIPrefix+"/auth/login", "application/json",
		bytes.NewReader([]byte(fmt.Sprintf(`{"password":%q}`, password))))
	if err != nil {
		t.Fatalf("登录请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登录状态码 = %d, 期望 200", resp.StatusCode)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "afb_session" {
			return c
		}
	}
	t.Fatal("登录响应缺少会话 Cookie")
	return nil
}

// TestMasterSSEStream 验证：SSE 端点返回 text/event-stream 且帧格式正确。
func TestMasterSSEStream(t *testing.T) {
	m, srv := newTestMaster(t, true)
	if err := m.Store().SetPassword("known-password"); err != nil {
		t.Fatalf("设置密码失败: %v", err)
	}
	jar := loginCookie(t, srv, "known-password")

	req, _ := http.NewRequest(http.MethodGet, srv.URL+protocol.APIPrefix+"/stream", nil)
	req.AddCookie(jar)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, 期望 text/event-stream", ct)
	}

	buf := make([]byte, 512)
	n, err := resp.Body.Read(buf)
	if err != nil {
		t.Fatalf("读取 SSE 帧失败: %v", err)
	}
	frame := string(buf[:n])
	if len(frame) == 0 || frame[0] != 'e' {
		t.Errorf("SSE 帧格式错误: %q", frame)
	}
	if !bytes.Contains(buf[:n], []byte("event: ")) || !bytes.Contains(buf[:n], []byte("data: ")) {
		t.Errorf("SSE 帧缺少 event/data 字段: %q", frame)
	}
}

// TestMasterDispatchesBandwidthLimit 验证：下发给 slave 的带宽上限 =
// per-slave 覆盖（>0 时优先），否则用全局缺省标称带宽（默认 1Gbps）。
func TestMasterDispatchesBandwidthLimit(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	createAndStart := func() string {
		taskID, err := m.Tasks().Create(TaskSpec{
			Name: "t", Kind: "generic_upload", TargetConcurrency: 10, RampSeconds: 30,
			Scenario: protocol.ScenarioSpec{Kind: "generic_upload", BaseURL: "http://x", FileCount: 2, FileSize: 1024},
		})
		if err != nil {
			t.Fatalf("创建任务失败: %v", err)
		}
		if err := m.Tasks().Start(taskID); err != nil {
			t.Fatalf("启动任务失败: %v", err)
		}
		return taskID
	}

	// ① 缺省：全局标称带宽 1Gbps。
	createAndStart()
	var poll protocol.PollResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/task/poll", reg.Token,
		protocol.PollRequest{LastVersion: 0, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("未收到 start 指令")
	}
	if poll.Command.Settings.BandwidthLimitBps != DefaultBandwidthBps {
		t.Errorf("缺省带宽上限 = %d, 期望 %d", poll.Command.Settings.BandwidthLimitBps, DefaultBandwidthBps)
	}
	if poll.Command.Settings.DiskWatermark != DefaultDiskWatermark {
		t.Errorf("缺省磁盘水位 = %v, 期望 %v", poll.Command.Settings.DiskWatermark, DefaultDiskWatermark)
	}

	// ② per-slave 覆盖优先。
	if err := m.Registry().SetSettings(reg.SlaveID, 500_000_000, 0.85); err != nil {
		t.Fatalf("设置 slave 参数失败: %v", err)
	}
	createAndStart()
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/task/poll", reg.Token,
		protocol.PollRequest{LastVersion: poll.Command.Version, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("未收到指令")
	}
	if poll.Command.Settings.BandwidthLimitBps != 500_000_000 {
		t.Errorf("per-slave 覆盖后的带宽上限 = %d, 期望 500000000", poll.Command.Settings.BandwidthLimitBps)
	}
	if poll.Command.Settings.DiskWatermark != 0.85 {
		t.Errorf("per-slave 磁盘水位 = %v, 期望 0.85", poll.Command.Settings.DiskWatermark)
	}

	// ③ 全局缺省可配置（设置页改「缺省标称带宽」→ 下发随之变化）。
	if err := m.Store().SetSetting("bandwidth_limit_bps", "2000000000"); err != nil {
		t.Fatalf("写全局设置失败: %v", err)
	}
	createAndStart()
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/task/poll", reg.Token,
		protocol.PollRequest{LastVersion: poll.Command.Version, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("未收到指令")
	}
	// 该 slave 有 per-slave 覆盖，仍应下发覆盖值。
	if poll.Command.Settings.BandwidthLimitBps != 500_000_000 {
		t.Errorf("带宽上限 = %d, 期望 per-slave 覆盖 500000000", poll.Command.Settings.BandwidthLimitBps)
	}
}

// TestMasterDefaultBandwidthLimitSettingIsSeeded 验证：首次启动写入缺省标称带宽。
func TestMasterDefaultBandwidthLimitSettingIsSeeded(t *testing.T) {
	m, _ := newTestMaster(t, true)
	raw, err := m.Store().GetSetting("bandwidth_limit_bps")
	if err != nil {
		t.Fatalf("读取缺省带宽设置失败: %v", err)
	}
	if raw != "1000000000" {
		t.Errorf("缺省标称带宽 = %q, 期望 1000000000", raw)
	}
}

// TestMonitorSlaveGetsNoQuotaAndNoCommand 验证：monitor 节点不参与配额分配、不被下发压测指令。
func TestMonitorSlaveGetsNoQuotaAndNoCommand(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var worker, monitor protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "worker1", Role: "worker"}, &worker)
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "artifactory-node", Role: "monitor"}, &monitor)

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

	// monitor 不应有配额。
	rtMonitor, ok := m.Registry().Get(monitor.SlaveID)
	if !ok {
		t.Fatal("monitor 未注册")
	}
	if rtMonitor.Quota != 0 {
		t.Errorf("monitor 配额 = %d, 期望 0", rtMonitor.Quota)
	}
	if rtMonitor.Role != string(protocol.SlaveRoleMonitor) {
		t.Errorf("monitor role = %q", rtMonitor.Role)
	}

	// worker 应拿到全部配额。
	rtWorker, _ := m.Registry().Get(worker.SlaveID)
	if rtWorker.Quota != 100 {
		t.Errorf("worker 配额 = %d, 期望 100（monitor 不参与分配）", rtWorker.Quota)
	}

	// worker 能拿到 start 指令。
	var poll protocol.PollResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+worker.SlaveID+"/task/poll", worker.Token,
		protocol.PollRequest{LastVersion: 0, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("worker 未收到 start 指令")
	}
	if poll.Command.Settings.BandwidthLimitBps != DefaultBandwidthBps {
		t.Errorf("worker 带宽上限 = %d, 期望 %d", poll.Command.Settings.BandwidthLimitBps, DefaultBandwidthBps)
	}

	// monitor 不应收到任何指令。
	var monitorPoll protocol.PollResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+monitor.SlaveID+"/task/poll", monitor.Token,
		protocol.PollRequest{LastVersion: 0, WaitSecs: 1}, &monitorPoll)
	if monitorPoll.Command != nil {
		t.Errorf("monitor 收到了指令 %+v, 期望无指令", monitorPoll.Command)
	}

	// 任务从属记录里不应包含 monitor。
	slaves, err := m.Store().ListTaskSlaves(taskID)
	if err != nil {
		t.Fatalf("查询任务从属记录失败: %v", err)
	}
	for _, row := range slaves {
		if row.SlaveID == monitor.SlaveID {
			t.Error("monitor 不应出现在任务从属记录里")
		}
	}
}

// TestMonitorOSMetricsAreNotAggregatedIntoLoad 验证：monitor 的 OS 指标被采集，
// 但不混入压测任务的并发/吞吐统计。
func TestMonitorOSMetricsAreNotAggregatedIntoLoad(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var monitor protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "artifactory-node", Role: "monitor"}, &monitor)

	// 上报一帧：带 OS 指标，同时故意带上压测 load（模拟旧版 slave 误发）。
	rep := protocol.ReportRequest{
		SlaveID: monitor.SlaveID,
		Seq:     1,
		Role:    string(protocol.SlaveRoleMonitor),
		OS: &metrics.OSMetrics{
			CPUPercent:    42.5,
			MemTotalBytes: 1 << 34,
			MemUsedBytes:  1 << 33,
			NetRxBps:      1024,
			NetTxBps:      2048,
		},
		Load: &metrics.LoadMetrics{
			AttemptsTotal: 999,
			CompletedOK:   999,
		},
	}
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+monitor.SlaveID+"/report", monitor.Token, rep, nil)

	// OS 指标应被采集（registry 的运行时状态）。
	rt, ok := m.Registry().Get(monitor.SlaveID)
	if !ok {
		t.Fatal("monitor 未注册")
	}
	if rt.OS.CPUPercent != 42.5 {
		t.Errorf("monitor 的 CPU 指标 = %v, 期望 42.5", rt.OS.CPUPercent)
	}
	if rt.OS.MemUsedBytes != 1<<33 {
		t.Errorf("monitor 的内存指标 = %v, 期望 %d", rt.OS.MemUsedBytes, 1<<33)
	}

	// 但压测统计不能混入。
	snap := m.Aggregator().Snapshot("")
	if snap.AttemptsTotal != 0 {
		t.Errorf("全局尝试总数 = %d, 期望 0（monitor 不参与压测统计）", snap.AttemptsTotal)
	}
	if snap.CompletedOK != 0 {
		t.Errorf("全局完成数 = %d, 期望 0", snap.CompletedOK)
	}
	if snap.ActualConcurrency != 0 {
		t.Errorf("全局实际并发 = %d, 期望 0", snap.ActualConcurrency)
	}
	if got := m.Aggregator().GlobalLatency().Count; got != 0 {
		t.Errorf("全局延迟计数 = %d, 期望 0", got)
	}
}

// TestBaselineTaskPassesCredentialToSlave 验证：基线任务带 credential_id 时，
// 下发给 slave 的指令里 Scenario.Credential 非空（这是基线能跑通的前提）。
func TestBaselineTaskPassesCredentialToSlave(t *testing.T) {
	m, srv := newTestMaster(t, true)

	// 建一条凭据。
	keyring, err := storage.NewKeyring(m.Store())
	if err != nil {
		t.Fatalf("初始化 keyring 失败: %v", err)
	}
	ct, nonce, err := keyring.Encrypt([]byte("test-secret"))
	if err != nil {
		t.Fatalf("加密凭据失败: %v", err)
	}
	now := time.Now().UTC()
	if err := m.Store().UpsertCredential(storage.CredentialRow{
		ID: "cred_test", Name: "bench", Kind: "basic", Username: "admin",
		SecretCT: ct, SecretNonce: nonce, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("写入凭据失败: %v", err)
	}

	// 注册一个 slave 以便下发指令。
	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	// 创建带 credential_id 的基线任务。
	body := map[string]any{
		"name":          "基线",
		"targets":       []map[string]any{{"name": "lb", "url": "http://lb:8082", "repo": "bench-local"}},
		"iterations":    1,
		"file_size":     1024,
		"credential_id": "cred_test",
	}
	cookie := browserSession(t, m, srv)
	var created map[string]any
	if code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/baseline", body, &created); code != http.StatusOK {
		t.Fatalf("创建基线任务状态码 = %d, 期望 200", code)
	}
	taskID, _ := created["id"].(string)
	if taskID == "" {
		t.Fatalf("创建基线任务失败: %v", created)
	}

	var poll protocol.PollResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/task/poll", reg.Token,
		protocol.PollRequest{LastVersion: 0, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("未收到 start 指令")
	}
	if poll.Command.Scenario.Credential == nil {
		t.Fatal("下发的指令里 Scenario.Credential 为空：凭据没有传到 slave")
	}
	if poll.Command.Scenario.Credential.Secret != "test-secret" {
		t.Errorf("下发的凭据密文 = %q, 期望 test-secret", poll.Command.Scenario.Credential.Secret)
	}
	if poll.Command.Scenario.Credential.Kind != "basic" {
		t.Errorf("下发的凭据类型 = %q, 期望 basic", poll.Command.Scenario.Credential.Kind)
	}
}

// TestBaselineTaskWithoutCredentialLogsWarning 验证：基线任务不带 credential_id 时
// 明确记录告警日志（而不是静默无凭据）。
func TestBaselineTaskWithoutCredentialLogsWarning(t *testing.T) {
	m, srv := newTestMaster(t, true)

	// 捕获 slog 输出。
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(previous)

	body := map[string]any{
		"name":       "基线-无凭据",
		"targets":    []map[string]any{{"name": "lb", "url": "http://lb:8082", "repo": "bench-local"}},
		"iterations": 1,
		"file_size":  1024,
	}
	cookie := browserSession(t, m, srv)
	var created map[string]any
	if code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/baseline", body, &created); code != http.StatusOK {
		t.Fatalf("创建基线任务状态码 = %d, 期望 200", code)
	}

	if !strings.Contains(buf.String(), "未配置凭据") {
		t.Errorf("基线任务缺凭据时应记录告警日志，实际日志：%s", buf.String())
	}
}

// TestBaselineTaskPerTargetHeaderIsPreserved 验证：基线目标自带的请求头会原样下发
// （各节点用不同账号的场景）。
func TestBaselineTaskPerTargetHeaderIsPreserved(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	body := map[string]any{
		"name": "基线-多账号",
		"targets": []map[string]any{{
			"name":   "lb",
			"url":    "http://lb:8082",
			"repo":   "bench-local",
			"header": map[string]string{"Authorization": "Bearer per-target-token"},
		}},
		"iterations": 1,
		"file_size":  1024,
	}
	cookie := browserSession(t, m, srv)
	var created map[string]any
	if code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/baseline", body, &created); code != http.StatusOK {
		t.Fatalf("创建基线任务状态码 = %d, 期望 200", code)
	}

	var poll protocol.PollResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/task/poll", reg.Token,
		protocol.PollRequest{LastVersion: 0, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("未收到 start 指令")
	}
	targets := poll.Command.Scenario.BaselineTargets
	if len(targets) != 1 {
		t.Fatalf("下发的基线目标数 = %d, 期望 1", len(targets))
	}
	if got := targets[0].Header["Authorization"]; got != "Bearer per-target-token" {
		t.Errorf("下发的 per-target Authorization = %q, 期望 Bearer per-target-token", got)
	}
}

// TestBaselineTaskUsesSavedTarget 验证：基线目标可以选择「已保存目标」，
// master 下发前把它解析成最终 URL / 仓库 / 凭据，而不是要求前端自己拼 URL。
func TestBaselineTaskUsesSavedTarget(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	keyring, err := storage.NewKeyring(m.Store())
	if err != nil {
		t.Fatalf("初始化 keyring 失败: %v", err)
	}
	ct, nonce, err := keyring.Encrypt([]byte("saved-secret"))
	if err != nil {
		t.Fatalf("加密凭据失败: %v", err)
	}
	now := time.Now().UTC()
	if err := m.Store().UpsertCredential(storage.CredentialRow{
		ID: "cred_saved", Name: "saved", Kind: "basic", Username: "admin",
		SecretCT: ct, SecretNonce: nonce, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("写入凭据失败: %v", err)
	}
	if err := m.Store().UpsertTarget(storage.TargetRow{
		ID: "tgt_saved", Name: "node-x", BaseURL: "http://artifactory.example.com:8082",
		RepoPath: "bench-local", CredentialID: "cred_saved", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("写入目标失败: %v", err)
	}

	body := map[string]any{
		"name": "基线-已保存目标",
		// 只给 target_id；URL/仓库/凭据都由 master 从已保存目标解析。
		"targets":    []map[string]any{{"target_id": "tgt_saved"}},
		"iterations": 1,
		"file_size":  1024,
	}
	cookie := browserSession(t, m, srv)
	var created map[string]any
	if code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/baseline", body, &created); code != http.StatusOK {
		t.Fatalf("创建基线任务状态码 = %d, 期望 200", code)
	}

	var poll protocol.PollResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/task/poll", reg.Token,
		protocol.PollRequest{LastVersion: 0, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("未收到 start 指令")
	}
	targets := poll.Command.Scenario.BaselineTargets
	if len(targets) != 1 {
		t.Fatalf("下发的基线目标数 = %d, 期望 1", len(targets))
	}
	tg := targets[0]
	if tg.URL != "http://artifactory.example.com:8082/artifactory" {
		t.Errorf("下发 URL = %q, 期望补回 /artifactory", tg.URL)
	}
	if tg.Repo != "bench-local" {
		t.Errorf("下发仓库 = %q, 期望 bench-local", tg.Repo)
	}
	if tg.Credential == nil || tg.Credential.Secret != "saved-secret" {
		t.Errorf("下发凭据 = %+v, 期望 saved-secret", tg.Credential)
	}
	if tg.TargetID != "" || tg.CredentialID != "" {
		t.Errorf("下发给 slave 的目标不应带内部 ID：target_id=%q credential_id=%q", tg.TargetID, tg.CredentialID)
	}
}

// TestPurgeRequiresRevokedSlave 验证：吊销后可以彻底删除，且删除后从列表/注册表消失；
// 未吊销的 slave 不允许直接删除。
func TestPurgeRequiresRevokedSlave(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)
	cookie := browserSession(t, m, srv)

	doDelete := func(path string) int {
		req, err := http.NewRequest(http.MethodDelete, srv.URL+path, nil)
		if err != nil {
			t.Fatalf("构造请求失败: %v", err)
		}
		req.AddCookie(cookie)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("请求失败: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// 未吊销 → 删除应被拒绝。
	if code := doDelete(protocol.APIPrefix + "/slaves/" + reg.SlaveID + "/purge"); code != http.StatusBadRequest {
		t.Fatalf("未吊销时删除状态码 = %d, 期望 400", code)
	}
	// 吊销后再删除。
	if code := doDelete(protocol.APIPrefix + "/slaves/" + reg.SlaveID); code != http.StatusNoContent {
		t.Fatalf("吊销状态码 = %d, 期望 204", code)
	}
	if code := doDelete(protocol.APIPrefix + "/slaves/" + reg.SlaveID + "/purge"); code != http.StatusNoContent {
		t.Fatalf("删除状态码 = %d, 期望 204", code)
	}

	if _, ok := m.Registry().Get(reg.SlaveID); ok {
		t.Error("删除后注册表仍能查到该 slave")
	}
	if _, err := m.Store().GetSlave(reg.SlaveID); err == nil {
		t.Error("删除后数据库仍能查到该 slave")
	}
}

// TestTaskStartResetsLatencyHistogram 验证：新任务开始时全局/单 slave 延迟 histogram
// 必须清空。否则 p95 会把上一个任务的尝试算进来（跨任务污染）。
func TestTaskStartResetsLatencyHistogram(t *testing.T) {
	m, srv := newTestMaster(t, true)
	worker := registerTrusted(t, m, srv, "node1", "worker")

	// 先让聚合器里有一个「旧任务」的延迟数据。
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+worker.SlaveID+"/report", worker.Token,
		protocol.ReportRequest{
			SlaveID: worker.SlaveID, Seq: 1, TaskID: "tsk_old",
			Latency: sampleLatencyDelta(t, 10),
			Load:    &metrics.LoadMetrics{AttemptsTotal: 1},
		}, nil)
	if got := m.Aggregator().GlobalLatency().Count; got == 0 {
		t.Fatal("旧任务延迟未进入全局 histogram")
	}

	body := map[string]any{
		"name": "新任务", "kind": "generic_upload",
		"base_url": "http://example.com/artifactory", "repo_path": "bench-local",
		"file_size": 1024, "file_count": 1, "target_concurrency": 1,
	}
	cookie := browserSession(t, m, srv)
	var created map[string]any
	if code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/generic", body, &created); code != http.StatusOK {
		t.Fatalf("创建任务状态码 = %d, 期望 200", code)
	}
	if got := m.Aggregator().GlobalLatency().Count; got != 0 {
		t.Errorf("新任务开始时全局延迟计数 = %d, 期望 0（旧任务数据必须清空）", got)
	}
	if got := m.Aggregator().SlaveLatency(worker.SlaveID).Count; got != 0 {
		t.Errorf("新任务开始时单 slave 延迟计数 = %d, 期望 0", got)
	}
}

// TestFinalizeWritesPerSlaveLatency 验证：历史报告「各 slave 汇总」里的 p50/p95/p99
// 来自该 slave 的 histogram 快照，而不是被漏写成 0。
func TestFinalizeWritesPerSlaveLatency(t *testing.T) {
	m, srv := newTestMaster(t, true)
	worker := registerTrusted(t, m, srv, "node1", "worker")

	taskID, err := m.Tasks().Create(TaskSpec{
		Name: "latency-summary", Kind: "generic_upload", TargetConcurrency: 1,
		Scenario: protocol.ScenarioSpec{
			Kind: "generic_upload", BaseURL: "http://example.com/artifactory",
			RepoPath: "bench-local", FileSize: 1024, FileCount: 1,
		},
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := m.Tasks().Start(taskID); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}

	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+worker.SlaveID+"/report", worker.Token,
		protocol.ReportRequest{
			SlaveID: worker.SlaveID, Seq: 1, TaskID: taskID,
			Latency: sampleLatencyDelta(t, 10),
			Load:    &metrics.LoadMetrics{AttemptsTotal: 1},
		}, nil)

	if err := m.Tasks().Stop(taskID); err != nil {
		t.Fatalf("停止任务失败: %v", err)
	}
	if err := m.Tasks().Finalize(taskID); err != nil {
		t.Fatalf("汇总任务失败: %v", err)
	}
	rows, err := m.Store().ListTaskSummarySlaves(taskID)
	if err != nil {
		t.Fatalf("读取单 slave 汇总失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("单 slave 汇总行数 = %d, 期望 1", len(rows))
	}
	if rows[0].P50Ms <= 0 || rows[0].P95Ms <= 0 || rows[0].P99Ms <= 0 {
		t.Errorf("单 slave 汇总分位应非 0，实际 p50=%v p95=%v p99=%v",
			rows[0].P50Ms, rows[0].P95Ms, rows[0].P99Ms)
	}
}

// TestGenericDefaultsFileCountAndHonorsZeroRamp 验证：
// ① 文件数不传时直接用目标并发（1 并发 : 1 文件）；
// ② ramp_seconds=0 保持 0（立即拉满），不再被默认成 30。
func TestGenericDefaultsFileCountAndHonorsZeroRamp(t *testing.T) {
	m, srv := newTestMaster(t, true)
	worker := registerTrusted(t, m, srv, "node1", "worker")

	body := map[string]any{
		"name": "auto-file-count", "kind": "generic_upload",
		"base_url": "http://example.com/artifactory", "repo_path": "bench-local",
		"file_size": 1024, "target_concurrency": 7, "ramp_seconds": 0,
	}
	cookie := browserSession(t, m, srv)
	var created map[string]any
	if code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/generic", body, &created); code != http.StatusOK {
		t.Fatalf("创建任务状态码 = %d", code)
	}
	var poll protocol.PollResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+worker.SlaveID+"/task/poll", worker.Token,
		protocol.PollRequest{LastVersion: 0, WaitSecs: 1}, &poll)
	if poll.Command == nil {
		t.Fatal("未收到 start 指令")
	}
	if got := poll.Command.Scenario.FileCount; got != 7 {
		t.Errorf("下发的 file_count = %d, 期望 7（自动取目标并发）", got)
	}
	if got := poll.Command.RampSecs; got != 0 {
		t.Errorf("下发的 ramp_secs = %d, 期望 0（立即拉满）", got)
	}
}

// TestReportPersistsRequestLogsAndDestinations 验证：
// ① 开启请求明细时，随上报写入 master 数据目录的 CSV 文件；
// ② 目标流量进入 TopDestinations 与采样点 os_detail，供前端 Top 表/历史报告使用。
func TestReportPersistsRequestLogsAndDestinations(t *testing.T) {
	m, srv := newTestMaster(t, true)
	worker := registerTrusted(t, m, srv, "node1", "worker")
	if err := m.Store().SetSetting("request_log_enabled", "1"); err != nil {
		t.Fatalf("设置请求明细开关失败: %v", err)
	}

	now := time.Now().UTC()
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+worker.SlaveID+"/report", worker.Token,
		protocol.ReportRequest{
			SlaveID: worker.SlaveID, Seq: 1, TaskID: "tsk_req", Role: "worker",
			Destinations: []protocol.DestinationStat{{
				Host: "art.example.com", IP: "10.0.0.1", Requests: 3, TxBytes: 1024, RxBytes: 2048,
			}},
			Requests: []protocol.RequestRecord{{
				TS: now, Direction: "download", Method: "GET", URL: "http://art.example.com/a",
				Host: "art.example.com", IP: "10.0.0.1", Status: 200, DurationMs: 12.5, Bytes: 2048,
			}},
		}, nil)

	path := m.requestLogs.Path("tsk_req")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取请求明细文件失败: %v", err)
	}
	if !strings.Contains(string(raw), "art.example.com") {
		t.Errorf("请求明细文件内容 = %s", raw)
	}
	top := m.Aggregator().TopDestinations(10)
	if len(top) != 1 || top[0].Host != "art.example.com" || top[0].TxBytes+top[0].RxBytes != 3072 {
		t.Errorf("目标流量 Top = %+v", top)
	}
	m.flushSamples()
	samples, err := m.Store().ListSamples("tsk_req", "", time.Time{}, 10)
	if err != nil || len(samples) == 0 {
		t.Fatalf("读取采样点失败: %+v, %v", samples, err)
	}
	if samples[0].OSDetail["destinations"] == nil {
		t.Error("采样点未写入 destinations")
	}
}

// TestTaskDetailExposesLiveCountersAndPersistsConcurrency 验证：
// ① 运行中的任务详情带实时计数（live 段），不必等汇总；
// ② 调并发后目标并发落库（API/历史报告能看到新值）。
func TestTaskDetailExposesLiveCountersAndPersistsConcurrency(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	taskID, err := m.Tasks().Create(TaskSpec{
		Name: "t", Kind: "generic_upload", TargetConcurrency: 10, RampSeconds: 30,
		Scenario: protocol.ScenarioSpec{Kind: "generic_upload", BaseURL: "http://x", FileCount: 2, FileSize: 1024},
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := m.Tasks().Start(taskID); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}

	// 上报一拍制造实时计数。
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/report", reg.Token,
		protocol.ReportRequest{
			SlaveID: reg.SlaveID, Seq: 1, TaskID: taskID,
			Load: &metrics.LoadMetrics{AttemptsTotal: 42, AttemptsFailed: 3, CompletedOK: 39, BytesUploaded: 4096},
		}, nil)

	// ① 任务详情应带 live 段（运行中也有实时计数）。
	cookie := browserSession(t, m, srv)
	_ = cookie
	var detail map[string]any
	if code := getBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/"+taskID, &detail); code != http.StatusOK {
		t.Fatalf("查询任务详情状态码 = %d, 期望 200", code)
	}
	live, ok := detail["live"].(map[string]any)
	if !ok {
		t.Fatalf("任务详情缺少 live 段: %v", detail)
	}
	if got := live["attempts_total"]; got != float64(42) {
		t.Errorf("live.attempts_total = %v, 期望 42", got)
	}
	if got := live["completed_ok"]; got != float64(39) {
		t.Errorf("live.completed_ok = %v, 期望 39", got)
	}

	// ② 调并发后目标并发要落库。
	if err := m.Tasks().SetConcurrency(taskID, 20, 5); err != nil {
		t.Fatalf("调并发失败: %v", err)
	}
	row, err := m.Store().GetTask(taskID)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if row.TargetConcurrency != 20 {
		t.Errorf("落库的目标并发 = %d, 期望 20", row.TargetConcurrency)
	}
	if row.RampSeconds != 5 {
		t.Errorf("落库的过渡时长 = %d, 期望 5", row.RampSeconds)
	}
}

// TestSetConcurrencyAcceptsBothFieldNames 验证：调并发同时接受
// target_concurrency（规范名）与 target（兼容别名），且拒绝 0。
func TestSetConcurrencyAcceptsBothFieldNames(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)
	cookie := browserSession(t, m, srv)

	newTask := func() string {
		taskID, err := m.Tasks().Create(TaskSpec{
			Name: "t", Kind: "generic_upload", TargetConcurrency: 10, RampSeconds: 30,
			Scenario: protocol.ScenarioSpec{Kind: "generic_upload", BaseURL: "http://x", FileCount: 2, FileSize: 1024},
		})
		if err != nil {
			t.Fatalf("创建任务失败: %v", err)
		}
		if err := m.Tasks().Start(taskID); err != nil {
			t.Fatalf("启动任务失败: %v", err)
		}
		return taskID
	}

	// ① 规范字段名 target_concurrency
	taskID := newTask()
	if code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/"+taskID+"/concurrency",
		map[string]any{"target_concurrency": 20, "ramp_seconds": 3}, nil); code != http.StatusOK {
		t.Fatalf("调并发（规范名）状态码 = %d, 期望 200", code)
	}
	if row, _ := m.Store().GetTask(taskID); row.TargetConcurrency != 20 {
		t.Errorf("落库目标并发 = %d, 期望 20", row.TargetConcurrency)
	}

	// ② 兼容别名 target
	taskID2 := newTask()
	if code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/"+taskID2+"/concurrency",
		map[string]any{"target": 30, "ramp_seconds": 3}, nil); code != http.StatusOK {
		t.Fatalf("调并发（别名）状态码 = %d, 期望 200", code)
	}
	if row, _ := m.Store().GetTask(taskID2); row.TargetConcurrency != 30 {
		t.Errorf("落库目标并发 = %d, 期望 30", row.TargetConcurrency)
	}

	// ③ 字段名写错（只给了别的字段）→ 400，而不是静默把并发调成 0。
	taskID3 := newTask()
	if code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/"+taskID3+"/concurrency",
		map[string]any{"concurrency": 40}, nil); code != http.StatusBadRequest {
		t.Errorf("字段名写错时状态码 = %d, 期望 400（不能静默当成 0）", code)
	}
	if row, _ := m.Store().GetTask(taskID3); row.TargetConcurrency != 10 {
		t.Errorf("被拒绝的请求不应改动目标并发，实际 %d", row.TargetConcurrency)
	}
}

// TestSampleFlusherWritesOnlyNewPoints 验证：采样点只落库一次
// （不能每 10 秒把同一批点重复写一遍，否则 sample 表无限膨胀）。
func TestSampleFlusherWritesOnlyNewPoints(t *testing.T) {
	m, srv := newTestMaster(t, true)
	taskID := "tsk_flush"

	// 先注册一个 trusted slave（未信任的 slave 不参与聚合）。
	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	// 连续上报 3 拍。
	for i := 0; i < 3; i++ {
		m.agg.Ingest(protocol.ReportRequest{
			SlaveID: reg.SlaveID, Seq: uint64(i + 1), TaskID: taskID,
			Timestamp: time.Now().UTC(),
			Load:      &metrics.LoadMetrics{AttemptsTotal: uint64(i + 1)},
		})
	}

	first := m.agg.TakeUnflushed(taskID)
	if len(first) != 3 {
		t.Fatalf("首次取出的新点 = %d, 期望 3", len(first))
	}
	second := m.agg.TakeUnflushed(taskID)
	if len(second) != 0 {
		t.Errorf("二次取出的新点 = %d, 期望 0（同一批点不应重复落库）", len(second))
	}

	// 再来一拍 → 只应取出这 1 个新点。
	m.agg.Ingest(protocol.ReportRequest{
		SlaveID: reg.SlaveID, Seq: 4, TaskID: taskID,
		Timestamp: time.Now().UTC(),
		Load:      &metrics.LoadMetrics{AttemptsTotal: 4},
	})
	third := m.agg.TakeUnflushed(taskID)
	if len(third) != 1 {
		t.Errorf("第三批新点 = %d, 期望 1", len(third))
	}

	// 环形缓冲仍保留全部点（供实时展示）。
	if got := len(m.agg.Series(taskID, "", time.Time{})); got != 4 {
		t.Errorf("环形缓冲点数 = %d, 期望 4（实时展示不受影响）", got)
	}
}

// TestFlushSamplesDoesNotDuplicateRows 验证：**真正的调用点** flushSamples 重复执行
// 不会产生重复行（之前只测了 TakeUnflushed，绕过了这个 bug）。
func TestFlushSamplesDoesNotDuplicateRows(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	// 上报 3 拍。
	for i := 0; i < 3; i++ {
		postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/report", reg.Token,
			protocol.ReportRequest{
				SlaveID: reg.SlaveID, Seq: uint64(i + 1), TaskID: "tsk_flush",
				Timestamp: time.Now().UTC(),
				Load:      &metrics.LoadMetrics{AttemptsTotal: uint64(10 * (i + 1)), CompletedOK: uint64(10 * (i + 1))},
			}, nil)
	}

	m.flushSamples()
	n1, err := m.Store().CountSamples("tsk_flush")
	if err != nil {
		t.Fatalf("统计采样点失败: %v", err)
	}
	if n1 == 0 {
		t.Fatal("首次 flush 应写入采样点")
	}

	// 再 flush 两次：行数不应增加。
	m.flushSamples()
	m.flushSamples()
	n2, err := m.Store().CountSamples("tsk_flush")
	if err != nil {
		t.Fatalf("统计采样点失败: %v", err)
	}
	if n2 != n1 {
		t.Errorf("重复 flush 后行数 = %d, 期望仍为 %d（同一批点不应重复落库）", n2, n1)
	}

	// 新增一拍后应只增加 1 行。
	postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/report", reg.Token,
		protocol.ReportRequest{
			SlaveID: reg.SlaveID, Seq: 4, TaskID: "tsk_flush",
			Timestamp: time.Now().UTC(),
			Load:      &metrics.LoadMetrics{AttemptsTotal: 40, CompletedOK: 40},
		}, nil)
	m.flushSamples()
	n3, err := m.Store().CountSamples("tsk_flush")
	if err != nil {
		t.Fatalf("统计采样点失败: %v", err)
	}
	if n3 != n1+1 {
		t.Errorf("新增一拍后行数 = %d, 期望 %d", n3, n1+1)
	}
}

// TestSampleRowsStoreIncrements 验证：落库口径是**本拍增量**（架构 §7 DDL），
// 而 SSE 实时快照里是累计值。
func TestSampleRowsStoreIncrements(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	for i, total := range []uint64{10, 25, 40} {
		postJSON(t, srv, protocol.APIPrefix+"/slaves/"+reg.SlaveID+"/report", reg.Token,
			protocol.ReportRequest{
				SlaveID: reg.SlaveID, Seq: uint64(i + 1), TaskID: "tsk_inc",
				Timestamp: time.Now().UTC(),
				Load:      &metrics.LoadMetrics{AttemptsTotal: total, CompletedOK: total},
			}, nil)
	}
	m.flushSamples()

	rows, err := m.Store().ListSamples("tsk_inc", "", time.Time{}, 0)
	if err != nil {
		t.Fatalf("读取采样点失败: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("采样点数 = %d, 期望 3", len(rows))
	}
	// 第一拍以 0 为基线（master 不知道首次上报前发生了什么）→ 增量等于当时的累计值；
	// 之后每拍增量 = 累计之差。
	want := []uint64{10, 15, 15}
	for i, row := range rows {
		if row.AttemptsTotal != want[i] {
			t.Errorf("第 %d 拍的 attempts_total 增量 = %d, 期望 %d", i+1, row.AttemptsTotal, want[i])
		}
	}
	// 实时快照仍是累计值。
	snap := m.Aggregator().Snapshot("tsk_inc")
	if snap.AttemptsTotal != 40 {
		t.Errorf("实时快照 attempts_total = %d, 期望 40（累计值）", snap.AttemptsTotal)
	}
}

// TestStopTimeoutFollowsGlobalSetting 验证：停止超时读全局设置，改设置后立即生效。
func TestStopTimeoutFollowsGlobalSetting(t *testing.T) {
	m, _ := newTestMaster(t, true)

	if got := m.Tasks().stopTimeoutDuration(); got != 30*time.Second {
		t.Errorf("缺省停止超时 = %v, 期望 30s", got)
	}
	if err := m.Store().SetSetting("stop_timeout_seconds", "120"); err != nil {
		t.Fatalf("写设置失败: %v", err)
	}
	if got := m.Tasks().stopTimeoutDuration(); got != 120*time.Second {
		t.Errorf("设置后的停止超时 = %v, 期望 120s", got)
	}
	// 越界值回落到缺省。
	if err := m.Store().SetSetting("stop_timeout_seconds", "9999"); err != nil {
		t.Fatalf("写设置失败: %v", err)
	}
	if got := m.Tasks().stopTimeoutDuration(); got != 30*time.Second {
		t.Errorf("越界设置后的停止超时 = %v, 期望回落到 30s", got)
	}
}

// TestTaskSummariesAreIndependentPerTask 验证：同一 slave 连跑两个任务时，
// 两个任务的汇总**互不累加**（master 按任务各自的最终上报结算）。
//
// slave 侧在收到 start 时重置计数器，因此每个任务的最终上报只含该任务的量；
// 本测试锁定 master 侧「按任务结算、不跨任务累加」的行为。
func TestTaskSummariesAreIndependentPerTask(t *testing.T) {
	m, srv := newTestMaster(t, true)

	bootstrap, _ := m.Store().EnsureBootstrapToken()
	var reg protocol.RegisterResponse
	postJSON(t, srv, protocol.APIPrefix+"/slaves/register", bootstrap,
		protocol.RegisterRequest{Hostname: "node1", Role: "worker"}, &reg)

	runTask := func(name string, attempts, failed, ok uint64, bytes uint64) storage.TaskSummary {
		t.Helper()
		taskID, err := m.Tasks().Create(TaskSpec{
			Name: name, Kind: "generic_upload", TargetConcurrency: 2, RampSeconds: 1,
			Scenario: protocol.ScenarioSpec{Kind: "generic_upload", BaseURL: "http://x", FileCount: 1, FileSize: 1024},
		})
		if err != nil {
			t.Fatalf("创建任务失败: %v", err)
		}
		if err := m.Tasks().Start(taskID); err != nil {
			t.Fatalf("启动任务失败: %v", err)
		}
		final := protocol.ReportRequest{
			SlaveID: reg.SlaveID, TaskID: taskID, Timestamp: time.Now().UTC(),
			Load: &metrics.LoadMetrics{
				AttemptsTotal: attempts, AttemptsFailed: failed, CompletedOK: ok,
				BytesUploaded: bytes, BytesDownloaded: bytes,
			},
		}
		if err := m.Tasks().ConfirmStop(taskID, reg.SlaveID, &final); err != nil {
			t.Fatalf("确认停止失败: %v", err)
		}
		sum, err := m.Store().GetTaskSummary(taskID)
		if err != nil {
			t.Fatalf("读取汇总失败: %v", err)
		}
		return sum
	}

	// 任务 1：8 次尝试、2 次完成、5MiB
	sum1 := runTask("任务1", 8, 6, 2, 5<<20)
	if sum1.AttemptsTotal != 8 || sum1.CompletedOK != 2 {
		t.Errorf("任务1 汇总 = attempts %d / ok %d, 期望 8 / 2", sum1.AttemptsTotal, sum1.CompletedOK)
	}
	if sum1.BytesUploaded != 5<<20 {
		t.Errorf("任务1 上传字节 = %d, 期望 %d", sum1.BytesUploaded, 5<<20)
	}

	// 任务 2：4 次尝试、3 次完成、3MiB —— 不应含任务 1 的量
	sum2 := runTask("任务2", 4, 1, 3, 3<<20)
	if sum2.AttemptsTotal != 4 {
		t.Errorf("任务2 汇总 attempts_total = %d, 期望 4（不得含任务1 的 8）", sum2.AttemptsTotal)
	}
	if sum2.CompletedOK != 3 {
		t.Errorf("任务2 汇总 completed_ok = %d, 期望 3（不得含任务1 的 2）", sum2.CompletedOK)
	}
	if sum2.BytesUploaded != 3<<20 {
		t.Errorf("任务2 汇总上传字节 = %d, 期望 %d（不得含任务1 的量）", sum2.BytesUploaded, 3<<20)
	}
}

// TestResolveAdminPassword 验证管理密码初始化语义：
// 首次启动用固定默认密码，二次启动沿用已设置密码，启动参数优先级最高。
func TestResolveAdminPassword(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	defer store.Close()

	// 首次启动：无参数、无已有密码 → 固定默认密码。
	if err := resolveAdminPassword(store, ""); err != nil {
		t.Fatalf("首次初始化失败: %v", err)
	}
	if !store.VerifyPassword(DefaultAdminPassword) {
		t.Fatalf("首次启动未使用默认密码 %q", DefaultAdminPassword)
	}

	// 用户修改密码后二次启动：沿用新密码，不回退到默认值。
	const changed = "user-changed-secret"
	if err := store.SetPassword(changed); err != nil {
		t.Fatalf("修改密码失败: %v", err)
	}
	if err := resolveAdminPassword(store, ""); err != nil {
		t.Fatalf("二次初始化失败: %v", err)
	}
	if !store.VerifyPassword(changed) {
		t.Fatal("二次启动未沿用已设置密码")
	}
	if store.VerifyPassword(DefaultAdminPassword) {
		t.Fatal("二次启动回退到了默认密码")
	}

	// 启动参数显式指定：覆盖已有密码。
	const provided = "provided-from-flag"
	if err := resolveAdminPassword(store, provided); err != nil {
		t.Fatalf("参数初始化失败: %v", err)
	}
	if !store.VerifyPassword(provided) {
		t.Fatal("启动参数未生效")
	}
}

// TestProbeTaskUsesSavedTargetWithoutURL 校验保存目标模式下不需要再填 URL。
func TestProbeTaskUsesSavedTargetWithoutURL(t *testing.T) {
	m, srv := newTestMaster(t, true)
	if err := m.Store().UpsertTarget(storage.TargetRow{
		ID: "tgt_probe", Name: "probe", BaseURL: "http://artifactory.example.com:8081",
		RepoPath: "bench-local", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("写入目标失败: %v", err)
	}
	cookie := browserSession(t, m, srv)
	var created struct {
		ID string `json:"id"`
	}
	code := postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/probe", map[string]any{
		"name": "probe saved target", "target_id": "tgt_probe",
		"context_path":       "/artifactory/api/system/ping",
		"target_concurrency": 1, "ramp_seconds": 0,
	}, &created)
	if code != http.StatusOK || created.ID == "" {
		t.Fatalf("保存目标拨测创建失败: code=%d id=%q", code, created.ID)
	}
	_ = postBrowserJSON(t, srv, cookie, protocol.APIPrefix+"/tasks/"+created.ID+"/stop", map[string]any{}, nil)
}
