package slave

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/scenario"
)

// fakeMaster 是 slave 端到端测试用的假 master。
type fakeMaster struct {
	mu sync.Mutex

	server *httptest.Server

	bootstrapToken string
	dedicatedToken string
	slaveID        string
	state          string

	registers    int
	registerAuth []string
	reports      []protocol.ReportRequest
	polls        int
	revoked      bool
	command      *protocol.Command // 有值时轮询直接返回该指令
	rejectToken  bool              // 模拟 master 清库：不再认识专属 token
}

// runAgentForTest 启动 agent.Run，并注册「先停执行器、再取消、最后等 Run 退出」的清理。
//
// 为什么不能只 go agent.Run + defer cancel：连续压测任务的后台槽位会在测试返回后
// 继续创建文件/重试，而 t.TempDir() 的清理可能已经开始 → 偶发
// "TempDir RemoveAll cleanup: directory not empty"（实测约 1/6 概率）。
// 清理顺序必须是：Abort 执行器 → Wait 槽位退出 → cancel → 等 Run 返回。
func runAgentForTest(t *testing.T, agent *Agent, ctx context.Context, cancel context.CancelFunc) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = agent.Run(ctx)
	}()
	t.Cleanup(func() {
		agent.executorMu.Lock()
		exec := agent.exec
		agent.executorMu.Unlock()
		if exec != nil {
			exec.Abort()
			waitCtx, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = exec.Wait(waitCtx)
			waitCancel()
		}
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
}

func newFakeMaster(t *testing.T) *fakeMaster {
	t.Helper()
	m := &fakeMaster{
		bootstrapToken: "bootstrap-token",
		dedicatedToken: "dedicated-token",
		slaveID:        "slv_fake",
		state:          string(protocol.SlaveStatePending),
	}
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.APIPrefix+"/slaves/register", m.handleRegister)
	mux.HandleFunc(protocol.APIPrefix+"/slaves/", m.handleSlave)
	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	return m
}

func (m *fakeMaster) handleRegister(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.registers++
	m.registerAuth = append(m.registerAuth, r.Header.Get("Authorization"))
	auth := r.Header.Get("Authorization")
	state := m.state
	token := ""
	switch auth {
	case "Bearer " + m.bootstrapToken:
		// 每次用引导码接入都下发一个新的专属 token（便于观察状态更新）。
		token = fmt.Sprintf("%s-%d", m.dedicatedToken, m.registers)
	case "Bearer " + m.dedicatedToken:
		if m.rejectToken {
			m.mu.Unlock()
			// token 无效（≠ 被吊销）：slave 应退回引导码重新接入。
			writeError(w, protocol.StatusUnauthorized, protocol.ErrInvalidToken, "token 无效")
			return
		}
		token = "" // 已接入过的 slave 不再下发 token
	default:
		m.mu.Unlock()
		writeError(w, protocol.StatusUnauthorized, protocol.ErrInvalidToken, "token 无效")
		return
	}
	m.mu.Unlock()
	writeJSON(w, protocol.RegisterResponse{SlaveID: m.slaveID, Token: token, State: state, Version: protocol.Version})
}

func (m *fakeMaster) handleSlave(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	revoked := m.revoked
	m.mu.Unlock()
	if revoked {
		writeError(w, protocol.StatusForbidden, protocol.ErrRevoked, "slave 已被吊销")
		return
	}

	switch {
	case strings.HasSuffix(r.URL.Path, "/report"):
		var rep protocol.ReportRequest
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "解析失败")
			return
		}
		m.mu.Lock()
		m.reports = append(m.reports, rep)
		m.mu.Unlock()
		writeJSON(w, protocol.ReportResponse{Accepted: true, State: m.state})
	case strings.HasSuffix(r.URL.Path, "/task/poll"):
		var req protocol.PollRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		m.mu.Lock()
		m.polls++
		cmd := m.command
		m.mu.Unlock()
		resp := protocol.PollResponse{State: m.state, WaitSecs: req.WaitSecs}
		if cmd != nil {
			copied := *cmd
			resp.Command = &copied
		}
		writeJSON(w, resp)
	default:
		writeError(w, protocol.StatusNotFound, protocol.ErrUnknownSlave, "未知路径")
	}
}

// setCommand 设置轮询时下发的指令。
func (m *fakeMaster) setCommand(cmd *protocol.Command) {
	m.mu.Lock()
	m.command = cmd
	m.mu.Unlock()
}

// lastReport 返回最近一帧上报。
func (m *fakeMaster) lastReport() (protocol.ReportRequest, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.reports) == 0 {
		return protocol.ReportRequest{}, false
	}
	return m.reports[len(m.reports)-1], true
}

// rejectDedicatedToken 让 master 不再认识专属 token（模拟 master 清库/重建）。
func (m *fakeMaster) rejectDedicatedToken(v bool) {
	m.mu.Lock()
	m.rejectToken = v
	m.mu.Unlock()
}

func (m *fakeMaster) setRevoked(v bool) {
	m.mu.Lock()
	m.revoked = v
	m.mu.Unlock()
}

func (m *fakeMaster) snapshot() (registers int, auths []string, reports []protocol.ReportRequest) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.registers, append([]string(nil), m.registerAuth...), append([]protocol.ReportRequest(nil), m.reports...)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(protocol.NewErrorBody(code, message))
}

// TestParseConnection 验证连接串解析。
func TestParseConnection(t *testing.T) {
	cases := []struct {
		raw   string
		token string
		host  string
		port  int
	}{
		{"afb://tok@127.0.0.1:8080", "tok", "127.0.0.1", 8080},
		{"afb://tok@example.com", "tok", "example.com", DefaultMasterPort},
		{"  afb://abc@10.0.0.1:9000  ", "abc", "10.0.0.1", 9000},
	}
	for _, c := range cases {
		got, err := ParseConnection(c.raw)
		if err != nil {
			t.Fatalf("ParseConnection(%q) 失败: %v", c.raw, err)
		}
		if got.Token != c.token || got.Host != c.host || got.Port != c.port {
			t.Errorf("ParseConnection(%q) = %+v, 期望 {%s %s %d}", c.raw, got, c.token, c.host, c.port)
		}
	}
	bad := []string{"", "http://tok@host:1", "afb://host:1", "afb://tok@", "afb://tok@host:abc"}
	for _, raw := range bad {
		if _, err := ParseConnection(raw); err == nil {
			t.Errorf("ParseConnection(%q) 应返回错误", raw)
		}
	}
}

// TestLocalStatePermissions 验证本地状态文件以 0600 落盘并可读回。
func TestLocalStatePermissions(t *testing.T) {
	dir := t.TempDir()
	path := LocalStatePath(dir)
	st := LocalState{SlaveID: "slv_1", Token: "tok", MasterURL: "http://127.0.0.1:8080", Role: "worker", Version: protocol.Version}
	if err := SaveLocalState(path, st); err != nil {
		t.Fatalf("SaveLocalState 失败: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("状态文件不存在: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("状态文件权限 = %o, 期望 600", info.Mode().Perm())
	}
	got, err := LoadLocalState(path)
	if err != nil {
		t.Fatalf("LoadLocalState 失败: %v", err)
	}
	if got != st {
		t.Errorf("读回状态 = %+v, 期望 %+v", got, st)
	}
	if _, err := LoadLocalState(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("文件不存在时应返回错误")
	}
}

// TestCountersLayersAreIndependent 验证尝试级与完成级计数互不干扰、状态码正确累加、
// 字节数只由成功请求累加。
func TestCountersLayersAreIndependent(t *testing.T) {
	c := NewCounters()

	// 一次失败尝试。
	c.RecordAttempt(scenario.DirectionUpload, 5*time.Millisecond, 500, nil)
	load := c.Load()
	if load.AttemptsTotal != 1 || load.AttemptsFailed != 1 {
		t.Errorf("尝试计数错误: %+v", load)
	}
	if load.CompletedOK != 0 {
		t.Errorf("完成数应仍为 0，实际 %d", load.CompletedOK)
	}
	if load.StatusCodes["500"] != 1 {
		t.Errorf("状态码分布 = %v", load.StatusCodes)
	}
	if load.BytesUploaded != 0 {
		t.Errorf("失败请求不应累加字节，实际 %d", load.BytesUploaded)
	}

	// 传输层错误。
	c.RecordAttempt(scenario.DirectionUpload, time.Millisecond, 0, fmt.Errorf("连接失败"))
	load = c.Load()
	if load.AttemptsFailed != 2 {
		t.Errorf("尝试失败数 = %d, 期望 2", load.AttemptsFailed)
	}
	if load.StatusCodes[StatusKeyError] != 1 {
		t.Errorf("传输层错误计数 = %v", load.StatusCodes)
	}

	// 一次成功完成。
	c.RecordCompleted(scenario.DirectionUpload, 1024)
	load = c.Load()
	if load.CompletedOK != 1 || load.UploadCompletedOK != 1 {
		t.Errorf("完成计数错误: %+v", load)
	}
	if load.BytesUploaded != 1024 {
		t.Errorf("上传字节 = %d, 期望 1024", load.BytesUploaded)
	}
	if load.DownloadCompletedOK != 0 {
		t.Errorf("下载完成数应 0")
	}

	// 下载方向。
	c.RecordCompleted(scenario.DirectionDownload, 2048)
	load = c.Load()
	if load.BytesDownloaded != 2048 {
		t.Errorf("下载字节 = %d, 期望 2048", load.BytesDownloaded)
	}
	if load.DownloadAttempts != 0 {
		t.Errorf("下载尝试数 = %d, 期望 0", load.DownloadAttempts)
	}
}

// TestCountersHistogramCountsEveryAttempt 验证每次尝试都计入 histogram。
func TestCountersHistogramCountsEveryAttempt(t *testing.T) {
	c := NewCounters()
	for i := 0; i < 7; i++ {
		c.RecordAttempt(scenario.DirectionUpload, 2*time.Millisecond, 500, nil)
	}
	if got := c.Histogram().TotalCount(); got != 7 {
		t.Errorf("histogram 计数 = %d, 期望 7", got)
	}
	delta, err := c.LatencyDelta()
	if err != nil {
		t.Fatalf("LatencyDelta 失败: %v", err)
	}
	if delta == nil || delta.Count != 7 {
		t.Fatalf("延迟差量 = %+v, 期望 count=7", delta)
	}
}

// TestAgentRegisterAndPersistToken 验证：引导码注册 → 拿到 slave_id + token → 落盘 0600；
// 第二次注册使用专属 token 且不再下发 token。
func TestAgentRegisterAndPersistToken(t *testing.T) {
	m := newFakeMaster(t)
	dataDir := t.TempDir()

	agent, err := NewAgent(AgentConfig{
		DataDir:        dataDir,
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		Role:           "worker",
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runAgentForTest(t, agent, ctx, cancel)

	waitFor(t, 5*time.Second, "首次注册完成", func() bool {
		registers, _, _ := m.snapshot()
		return registers >= 1
	})

	statePath := LocalStatePath(dataDir)
	waitFor(t, 5*time.Second, "本地状态落盘", func() bool {
		_, err := os.Stat(statePath)
		return err == nil
	})
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatalf("状态文件不存在: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("状态文件权限 = %o, 期望 600", info.Mode().Perm())
	}
	st, err := LoadLocalState(statePath)
	if err != nil {
		t.Fatalf("读取状态失败: %v", err)
	}
	if st.SlaveID != m.slaveID {
		t.Errorf("本地 slave_id = %q, 期望 %q", st.SlaveID, m.slaveID)
	}
	if st.Token == "" || !strings.HasPrefix(st.Token, m.dedicatedToken) {
		t.Errorf("本地 token = %q, 期望以 %q 开头", st.Token, m.dedicatedToken)
	}
	if st.Bootstrap != m.bootstrapToken {
		t.Errorf("本地引导码 = %q, 期望 %q", st.Bootstrap, m.bootstrapToken)
	}

	// 上报循环按间隔发出，body 含 os/load/latency。
	waitFor(t, 5*time.Second, "上报循环启动", func() bool {
		_, _, reports := m.snapshot()
		return len(reports) > 0
	})
	cancel()

	registers, auths, reports := m.snapshot()
	if registers < 1 {
		t.Fatal("注册次数不足")
	}
	if auths[0] != "Bearer "+m.bootstrapToken {
		t.Errorf("首次注册凭据 = %q, 期望引导码", auths[0])
	}
	if len(reports) == 0 {
		t.Fatal("未收到上报")
	}
	rep := reports[0]
	if rep.OS == nil {
		t.Error("上报缺少 os 字段")
	}
	if rep.Load == nil {
		t.Error("上报缺少 load 字段")
	}
	if rep.Latency == nil {
		t.Error("上报缺少 latency 字段")
	}
	if rep.SlaveID != m.slaveID {
		t.Errorf("上报 slave_id = %q", rep.SlaveID)
	}
	if rep.Seq == 0 {
		t.Error("上报 seq 应从 1 开始递增")
	}

	// 再次接入：使用本地持久化的专属 token，master 不再下发 token。
	agent2, err := NewAgent(AgentConfig{
		DataDir:        dataDir,
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go func() { _ = agent2.Run(ctx2) }()

	waitFor(t, 5*time.Second, "第二次注册完成", func() bool {
		registers, _, _ := m.snapshot()
		return registers >= 2
	})
	_, auths2, _ := m.snapshot()
	if auths2[1] != "Bearer "+st.Token {
		t.Errorf("第二次注册凭据 = %q, 期望专属 token %q", auths2[1], st.Token)
	}
}

// TestAgentStopsWhenRevoked 验证：master 返回 revoked 时 slave 退出且不再重试。
func TestAgentStopsWhenRevoked(t *testing.T) {
	m := newFakeMaster(t)
	m.setRevoked(true)

	agent, err := NewAgent(AgentConfig{
		DataDir:        t.TempDir(),
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- agent.Run(ctx) }()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("被吊销后 Run 应返回错误")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("被吊销后 Run 未退出")
	}

	registers, _, _ := m.snapshot()
	time.Sleep(200 * time.Millisecond)
	after, _, _ := m.snapshot()
	if after != registers {
		t.Errorf("被吊销后仍在重试注册: %d → %d", registers, after)
	}
}

// TestReconnectBackoff 验证重连间隔 ≥ 1s 且递增，上限 30s。
func TestReconnectBackoff(t *testing.T) {
	delay := reconnectMinDelay
	if delay < time.Second {
		t.Fatalf("首次重连间隔 = %v, 应 ≥ 1s", delay)
	}
	prev := delay
	for i := 0; i < 10; i++ {
		delay = nextBackoff(delay)
		if delay < prev {
			t.Fatalf("重连间隔递减: %v → %v", prev, delay)
		}
		if delay > reconnectMaxDelay {
			t.Fatalf("重连间隔超过上限: %v", delay)
		}
		prev = delay
	}
	if prev != reconnectMaxDelay {
		t.Errorf("重连间隔上限 = %v, 期望 %v", prev, reconnectMaxDelay)
	}
}

// TestJitterStaysInRange 验证抖动在 ±20% 范围内。
func TestJitterStaysInRange(t *testing.T) {
	base := 10 * time.Second
	for i := 0; i < 200; i++ {
		got := jitter(base)
		low := time.Duration(float64(base) * (1 - backoffJitterRatio))
		high := time.Duration(float64(base) * (1 + backoffJitterRatio))
		if got < low || got > high {
			t.Fatalf("抖动结果 %v 超出 [%v, %v]", got, low, high)
		}
	}
}

// TestAgentFallsBackToBootstrapWhenTokenInvalid 验证：slave 重启后专属 token 失效
// （master 清库）→ 退回引导码重新接入，而不是退出。
func TestAgentFallsBackToBootstrapWhenTokenInvalid(t *testing.T) {
	m := newFakeMaster(t)
	dataDir := t.TempDir()
	conn := fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://"))

	// ① 首次接入：拿到专属 token 并落盘。
	agent1, err := NewAgent(AgentConfig{
		DataDir:        dataDir,
		Connection:     conn,
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	go func() { _ = agent1.Run(ctx1) }()

	waitFor(t, 5*time.Second, "首次注册完成", func() bool {
		registers, _, _ := m.snapshot()
		return registers >= 1
	})
	st, err := LoadLocalState(LocalStatePath(dataDir))
	if err != nil {
		t.Fatalf("读取本地状态失败: %v", err)
	}
	if st.Token == "" {
		t.Fatal("本地状态应保存专属 token")
	}
	if st.Bootstrap != m.bootstrapToken {
		t.Errorf("本地状态的引导码 = %q, 期望 %q", st.Bootstrap, m.bootstrapToken)
	}

	// ② master 清库：不再认识该专属 token。
	m.rejectDedicatedToken(true)
	cancel1()

	// ③ slave 重启：用同一数据目录重新接入 → 应退回引导码。
	agent2, err := NewAgent(AgentConfig{
		DataDir:        dataDir,
		Connection:     conn,
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go func() { _ = agent2.Run(ctx2) }()

	// 等待出现「用引导码重新注册」的那一次（专属 token 被拒后的回退）。
	waitFor(t, 5*time.Second, "退回引导码重新接入", func() bool {
		_, auths, _ := m.snapshot()
		for i, auth := range auths {
			if i >= 1 && auth == "Bearer "+m.bootstrapToken {
				return true
			}
		}
		return false
	})

	registers, auths, _ := m.snapshot()
	if registers < 3 {
		t.Fatalf("注册次数 = %d, 期望 ≥ 3（专属 token 尝试 + 引导码回退）", registers)
	}
	if auths[1] != "Bearer "+st.Token {
		t.Errorf("第 2 次注册凭据 = %q, 期望专属 token %q（先试专属 token）", auths[1], st.Token)
	}
	if auths[2] != "Bearer "+m.bootstrapToken {
		t.Errorf("第 3 次注册凭据 = %q, 期望引导码（专属 token 失效后回退）", auths[2])
	}
	if agent2.SlaveID() == "" {
		t.Error("重新接入后应拿到 slave_id")
	}
	// 本地状态应更新为回退后新下发的专属 token。
	waitFor(t, 5*time.Second, "本地状态更新", func() bool {
		cur, err := LoadLocalState(LocalStatePath(dataDir))
		return err == nil && cur.Token != "" && cur.Token != st.Token
	})
}

// TestMonitorRefusesStartCommand 验证：monitor 角色收到 start 指令不会执行压测。
func TestMonitorRefusesStartCommand(t *testing.T) {
	m := newFakeMaster(t)
	m.setCommand(&protocol.Command{
		Type:    protocol.CommandStart,
		Version: 1,
		TaskID:  "tsk_monitor",
		Target:  10,
		Scenario: protocol.ScenarioSpec{
			Kind:      "generic_upload",
			BaseURL:   "http://127.0.0.1:1",
			FileSize:  1024,
			FileCount: 2,
		},
	})

	// 目标服务器：monitor 不应向它发起任何请求。
	var targetRequests int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&targetRequests, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	agent, err := NewAgent(AgentConfig{
		DataDir:        t.TempDir(),
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		Role:           string(protocol.SlaveRoleMonitor),
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runAgentForTest(t, agent, ctx, cancel)

	// 等待 monitor 收到并拒绝指令（上报里带拒绝原因）。
	waitFor(t, 5*time.Second, "monitor 拒绝压测指令", func() bool {
		rep, ok := m.lastReport()
		return ok && rep.Error != ""
	})

	rep, _ := m.lastReport()
	if rep.Phase != "idle" {
		t.Errorf("monitor 上报 phase = %q, 期望 idle", rep.Phase)
	}
	if !strings.Contains(rep.Error, "monitor") {
		t.Errorf("monitor 上报 error = %q, 期望包含 monitor", rep.Error)
	}
	if rep.Load != nil {
		t.Error("monitor 不应上报压测 load 指标")
	}
	if rep.Latency != nil {
		t.Error("monitor 不应上报延迟直方图")
	}
	if rep.Local != nil {
		t.Error("monitor 不应上报本地约束状态")
	}
	if rep.OS == nil {
		t.Error("monitor 应上报 OS 指标")
	}
	if got := atomic.LoadInt64(&targetRequests); got != 0 {
		t.Errorf("monitor 向目标发起了 %d 次请求, 期望 0（不执行压测）", got)
	}
}

// TestAgentRunsBaselineTaskWithCredential 验证：agent 收到基线 start 指令后
// 真的会上传（含文件池创建与凭据），而不是静默空转。
//
// 这条用例同时守住两个回归：
//   - 基线任务必须有文件池（否则 runBaseline 直接返回，任务永远 running 却零请求）；
//   - 基线请求必须带凭据（否则对需鉴权的 Artifactory 全部 401）。
func TestAgentRunsBaselineTaskWithCredential(t *testing.T) {
	m := newFakeMaster(t)

	var mu sync.Mutex
	authHeaders := []string{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	m.setCommand(&protocol.Command{
		Type:    protocol.CommandStart,
		Version: 1,
		TaskID:  "tsk_baseline",
		Target:  1,
		Scenario: protocol.ScenarioSpec{
			Kind:               "baseline",
			FileSize:           1024,
			FileCount:          1,
			BaselineIterations: 1,
			BaselineTargets: []protocol.BaselineTarget{{
				Name: "lb", URL: target.URL, Repo: "bench-local",
			}},
			Credential: &protocol.CredentialSpec{
				Kind: "basic", Username: "admin", Secret: "pw",
			},
		},
	})

	agent, err := NewAgent(AgentConfig{
		DataDir:        t.TempDir(),
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runAgentForTest(t, agent, ctx, cancel)

	waitFor(t, 10*time.Second, "基线任务发起上传/下载", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(authHeaders) >= 2
	})

	mu.Lock()
	defer mu.Unlock()
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:pw"))
	for i, got := range authHeaders {
		if got != want {
			t.Errorf("第 %d 个请求的 Authorization = %q, 期望 %q", i+1, got, want)
		}
	}
}

// TestAgentIgnoresDuplicateCommand 验证：版本不大于 CmdAck 的重复指令被忽略
// （协议 §2.1：slave 只接受比 CmdAck 大的版本），不会重复启动任务。
func TestAgentIgnoresDuplicateCommand(t *testing.T) {
	m := newFakeMaster(t)

	var mu sync.Mutex
	requests := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	// 假 master 对每次轮询都返回同一条指令（模拟 ack 丢失后 master 重发）。
	m.setCommand(&protocol.Command{
		Type:    protocol.CommandStart,
		Version: 1,
		TaskID:  "tsk_dup",
		Target:  1,
		Scenario: protocol.ScenarioSpec{
			Kind:               "baseline",
			FileSize:           1024,
			FileCount:          1,
			BaselineIterations: 1,
			BaselineTargets: []protocol.BaselineTarget{{
				Name: "lb", URL: target.URL, Repo: "bench-local",
			}},
		},
	})

	agent, err := NewAgent(AgentConfig{
		DataDir:        t.TempDir(),
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runAgentForTest(t, agent, ctx, cancel)

	waitFor(t, 10*time.Second, "基线任务发起请求", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return requests >= 2
	})
	// 再等几拍，让重复指令被投递多次。
	time.Sleep(500 * time.Millisecond)

	mu.Lock()
	got := requests
	mu.Unlock()
	// 1 轮 × (1 次上传 + 1 次下载) = 2 次；重复指令不应带来更多请求。
	if got != 2 {
		t.Errorf("请求数 = %d, 期望 2（重复指令应被忽略）", got)
	}
}

// TestAgentResetsCountersOnNewTask 验证：收到 start 指令时重置计数与延迟直方图，
// 保证「压测任务的指标只含该任务内的量」（否则第 N 个任务的报告含前 N-1 个任务的累计值）。
func TestAgentResetsCountersOnNewTask(t *testing.T) {
	m := newFakeMaster(t)
	agent, err := NewAgent(AgentConfig{
		DataDir:        t.TempDir(),
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}

	// 造一些「上一个任务」的计数与延迟样本。
	agent.counters.RecordCompleted(scenario.DirectionUpload, 1024)
	agent.counters.RecordAttempt(scenario.DirectionUpload, 5*time.Millisecond, 200, nil)
	if got := agent.counters.Load().BytesUploaded; got != 1024 {
		t.Fatalf("前置计数 = %d, 期望 1024", got)
	}
	if got := agent.counters.Histogram().TotalCount(); got != 1 {
		t.Fatalf("前置直方图计数 = %d, 期望 1", got)
	}

	// 先等注册完成（拿到 slave_id，文件池需要）。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runAgentForTest(t, agent, ctx, cancel)
	waitFor(t, 5*time.Second, "注册完成", func() bool { return agent.SlaveID() != "" })

	// 收到 start 指令 → 应重置。
	cmd := &protocol.Command{
		Type:    protocol.CommandStart,
		Version: 1,
		TaskID:  "tsk_new",
		Target:  1,
		Scenario: protocol.ScenarioSpec{
			Kind:      "generic_upload",
			BaseURL:   "http://127.0.0.1:1",
			FileSize:  1024,
			FileCount: 1,
		},
	}
	if err := agent.handleCommand(ctx, cmd); err != nil {
		t.Fatalf("处理 start 指令失败: %v", err)
	}

	load := agent.counters.Load()
	if load.BytesUploaded != 0 || load.AttemptsTotal != 0 || load.CompletedOK != 0 {
		t.Errorf("start 后计数应清零，实际 %+v", load)
	}
	if got := agent.counters.Histogram().TotalCount(); got != 0 {
		t.Errorf("start 后直方图应清零，实际计数 %d", got)
	}
}

// TestMonitorCountersNotResetByStart 验证：monitor 角色不执行压测，
// 也不会因为收到 start 指令而动计数（拒绝路径不应误伤）。
func TestMonitorCountersNotResetByStart(t *testing.T) {
	m := newFakeMaster(t)
	agent, err := NewAgent(AgentConfig{
		DataDir:        t.TempDir(),
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		Role:           string(protocol.SlaveRoleMonitor),
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	agent.counters.RecordCompleted(scenario.DirectionUpload, 4096)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := &protocol.Command{
		Type:     protocol.CommandStart,
		Version:  1,
		TaskID:   "tsk_monitor",
		Scenario: protocol.ScenarioSpec{Kind: "generic_upload", FileSize: 1024, FileCount: 1},
	}
	if err := agent.handleCommand(ctx, cmd); err != nil {
		t.Fatalf("处理 start 指令失败: %v", err)
	}
	if got := agent.counters.Load().BytesUploaded; got != 4096 {
		t.Errorf("monitor 的计数不应被 start 指令改动，实际 %d", got)
	}
}

// TestTaskSurvivesSessionCancel 验证：master 重启/长轮询断开不会杀掉正在跑的任务。
//
// 回归背景：startTask 曾把「长轮询 session 的 ctx」传给执行器，master 一重启，
// pollLoop 被取消 → 执行器 ctx 一起被取消 → 所有槽位退出，
// 表现为 master 显示 running、slave 实际并发 0 的僵尸任务。
func TestTaskSurvivesSessionCancel(t *testing.T) {
	m := newFakeMaster(t)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	agent, err := NewAgent(AgentConfig{
		DataDir:        t.TempDir(),
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	runAgentForTest(t, agent, ctx, cancel)
	waitFor(t, 5*time.Second, "注册完成", func() bool { return agent.SlaveID() != "" })

	// 模拟 pollLoop 的会话 ctx：启动任务后立刻取消它（等价于 master 重启）。
	sessionCtx, sessionCancel := context.WithCancel(context.Background())
	cmd := &protocol.Command{
		Type:    protocol.CommandStart,
		Version: 1,
		TaskID:  "tsk_survive",
		Target:  2,
		Scenario: protocol.ScenarioSpec{
			Kind: "generic_upload", BaseURL: target.URL, RepoPath: "bench-local",
			FileSize: 1024, FileCount: 2,
		},
	}
	if err := agent.handleCommand(sessionCtx, cmd); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}
	waitFor(t, 5*time.Second, "执行器拉起槽位", func() bool {
		actual, _, _ := agent.executorStats()
		return actual > 0
	})

	sessionCancel()
	time.Sleep(300 * time.Millisecond)

	actual, _, _ := agent.executorStats()
	if actual == 0 {
		t.Fatal("会话取消后执行器被一并停止，任务应继续运行")
	}
}

// TestNewTaskStopsPreviousExecutor 验证：新任务开始时，上一个任务的执行器被停掉
// （否则旧任务的槽位会继续发请求，压测流量叠加、白占带宽）。
func TestNewTaskStopsPreviousExecutor(t *testing.T) {
	m := newFakeMaster(t)

	var mu sync.Mutex
	requests := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	agent, err := NewAgent(AgentConfig{
		DataDir:        t.TempDir(),
		Connection:     fmt.Sprintf("afb://%s@%s", m.bootstrapToken, strings.TrimPrefix(m.server.URL, "http://")),
		ReportInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 失败: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runAgentForTest(t, agent, ctx, cancel)
	waitFor(t, 5*time.Second, "注册完成", func() bool { return agent.SlaveID() != "" })

	// 任务 1：持续上传。
	cmd1 := &protocol.Command{
		Type:    protocol.CommandStart,
		Version: 1,
		TaskID:  "tsk_1",
		Target:  2,
		Scenario: protocol.ScenarioSpec{
			Kind: "generic_upload", BaseURL: target.URL, RepoPath: "bench-local",
			FileSize: 1024, FileCount: 2,
		},
	}
	if err := agent.handleCommand(ctx, cmd1); err != nil {
		t.Fatalf("启动任务1失败: %v", err)
	}
	waitFor(t, 10*time.Second, "任务1 发起请求", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return requests > 0
	})

	// 记录任务 1 的执行器。
	agent.executorMu.Lock()
	oldExec := agent.exec
	agent.executorMu.Unlock()
	if oldExec == nil {
		t.Fatal("未取到任务 1 的执行器")
	}

	// 任务 2：开始后，任务 1 不应再发请求。
	cmd2 := &protocol.Command{
		Type:    protocol.CommandStart,
		Version: 2,
		TaskID:  "tsk_2",
		Target:  1,
		Scenario: protocol.ScenarioSpec{
			Kind: "generic_upload", BaseURL: target.URL, RepoPath: "bench-local",
			FileSize: 1024, FileCount: 1,
		},
	}
	if err := agent.handleCommand(ctx, cmd2); err != nil {
		t.Fatalf("启动任务2失败: %v", err)
	}
	// 断言：旧执行器的槽位已全部退出（实际并发归零）。
	actual, _, _ := oldExec.Stats()
	if actual != 0 {
		t.Errorf("新任务启动后，旧执行器的实际并发 = %d, 期望 0（旧任务应已停止）", actual)
	}
}
