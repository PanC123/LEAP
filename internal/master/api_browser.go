package master

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/scenario"
	"github.com/PanC123/LEAP/internal/storage"
)

// 浏览器侧 API 的请求体结构。
type (
	// loginRequest 是登录请求。
	loginRequest struct {
		Password string `json:"password"`
	}
	// weightRequest 是设置权重的请求。
	weightRequest struct {
		Weight int `json:"weight"`
	}
	// slaveNameRequest 是设置 slave 自定义名称的请求。
	slaveNameRequest struct {
		Name string `json:"name"`
	}
	// slaveSettingsRequest 是设置 slave 本地参数的请求。
	slaveSettingsRequest struct {
		BandwidthLimitBps uint64  `json:"bandwidth_limit_bps"`
		DiskWatermark     float64 `json:"disk_watermark"`
	}
	// evenWeightsRequest 是一键均分的请求。
	evenWeightsRequest struct {
		SlaveIDs []string `json:"slave_ids"`
	}
	// credentialRequest 是创建/更新凭据的请求。
	credentialRequest struct {
		Name     string `json:"name"`
		Kind     string `json:"kind"`
		Username string `json:"username"`
		Secret   string `json:"secret"`
	}
	// targetRequest 是创建/更新目标的请求。
	targetRequest struct {
		Name         string `json:"name"`
		BaseURL      string `json:"base_url"`
		RepoPath     string `json:"repo_path"`
		CredentialID string `json:"credential_id"`
	}
	// cleanupRequest 是清理历史数据的请求。
	cleanupRequest struct {
		// KeepDays 是保留天数（保留该天数内的任务与采样点）。
		KeepDays int `json:"keep_days"`
		// IncludeSamples 为真时同时清理采样点（默认仅清理任务）。
		IncludeSamples bool `json:"include_samples"`
	}
	// cleanupFilesRequest 是清理 slave 本地压测文件的请求。
	cleanupFilesRequest struct {
		// KeepDays 是保留天数：删除早于该天数的文件。
		KeepDays int `json:"keep_days"`
	}
	// targetTestRequest 是测试目标连通性的请求。
	targetTestRequest struct {
		// BaseURL 是要测试的地址（可带或不带 /artifactory）。
		BaseURL string `json:"base_url"`
		// ContextPath 是要探测的路径（默认 /api/system/ping）。
		ContextPath string `json:"context_path"`
		// CredentialID 是可选凭据（目标需要鉴权时）。
		CredentialID string `json:"credential_id"`
		// TargetID 是可选的已保存目标；用于复用它记录的凭据。
		TargetID string `json:"target_id"`
	}
	// genericTaskRequest 是创建通用并发任务的请求。
	genericTaskRequest struct {
		Name              string `json:"name"`
		Kind              string `json:"kind"`
		TargetID          string `json:"target_id"`
		BaseURL           string `json:"base_url"`
		RepoPath          string `json:"repo_path"`
		CredentialID      string `json:"credential_id"`
		FileSize          int64  `json:"file_size"`
		FileCount         int    `json:"file_count"`
		UploadPercent     int    `json:"upload_percent"`
		TargetConcurrency int    `json:"target_concurrency"`
		RampSeconds       int    `json:"ramp_seconds"`
		UploadMode        string `json:"upload_mode"`
		UniquePath        bool   `json:"unique_path"`
	}
	// probeTaskRequest 是创建 HTTP 拨测任务的请求。
	probeTaskRequest struct {
		Name              string            `json:"name"`
		URL               string            `json:"url"`
		Method            string            `json:"method"`
		Headers           map[string]string `json:"headers"`
		CredentialID      string            `json:"credential_id"`
		TargetConcurrency int               `json:"target_concurrency"`
		RampSeconds       int               `json:"ramp_seconds"`
		// Body 是请求体内容；BodyType 是其类型（json|text|form|xml|html|raw）。
		Body     string `json:"body"`
		BodyType string `json:"body_type"`
		// TargetID 是可选的 Artifactory 目标；填了则用「目标地址 + 上下文根」拼 URL。
		TargetID string `json:"target_id"`
		// ContextPath 是上下文根（如 /artifactory/api/system/ping）。
		ContextPath string `json:"context_path"`
	}
	// scriptRequest 是脚本下发请求。
	scriptRequest struct {
		Target  string `json:"target"` // master|all|slave
		SlaveID string `json:"slave_id"`
		Script  string `json:"script"`
	}
	// mavenRecordingRequest 是创建 Maven 录制的请求。
	mavenRecordingRequest struct {
		Name         string `json:"name"`
		Domain       string `json:"domain"`
		POM          string `json:"pom"`
		GAVCs        string `json:"gavcs"`
		Repo         string `json:"repo"`
		CredentialID string `json:"credential_id"`
	}
	// mavenImportRequest 是导入 Maven 请求文件的请求。
	mavenImportRequest struct {
		Name    string `json:"name"`
		Domain  string `json:"domain"`
		Content string `json:"content"`
	}
	// artifactImportRequest 是导入通用制品请求文件的请求。
	artifactImportRequest struct {
		Name    string `json:"name"`
		Domain  string `json:"domain"`
		Content string `json:"content"`
	}
	// artifactTaskRequest 是创建 Npm/Python/Docker 压测任务的请求。
	artifactTaskRequest struct {
		Name              string `json:"name"`
		RecordingID       string `json:"recording_id"`
		TargetConcurrency int    `json:"target_concurrency"`
		RampSeconds       int    `json:"ramp_seconds"`
		CredentialID      string `json:"credential_id"`
	}
	// mavenTaskRequest 是创建 Maven 压测任务的请求。
	mavenTaskRequest struct {
		Name              string `json:"name"`
		RecordingID       string `json:"recording_id"`
		TargetConcurrency int    `json:"target_concurrency"`
		RampSeconds       int    `json:"ramp_seconds"`
		CredentialID      string `json:"credential_id"`
	}
	// baselineTaskRequest 是创建基线任务的请求。
	baselineTaskRequest struct {
		Name        string                    `json:"name"`
		Targets     []protocol.BaselineTarget `json:"targets"`
		Iterations  int                       `json:"iterations"`
		FileSize    int64                     `json:"file_size"`
		RampSeconds int                       `json:"ramp_seconds"`
		// CredentialID 是任务级凭据（所有目标共用）。
		// 目标自带 header.authorization 时优先（各节点可用不同账号）。
		CredentialID string `json:"credential_id"`
	}
	// concurrencyRequest 是调并发请求。
	concurrencyRequest struct {
		// TargetConcurrency 是规范字段名（与任务表、SSE 快照一致）。
		TargetConcurrency int `json:"target_concurrency"`
		// Target 是历史别名（早期前端用的名字），仍被接受。
		Target      int `json:"target"`
		RampSeconds int `json:"ramp_seconds"`
	}
	// settingsRequest 是全局设置请求。
	settingsRequest struct {
		Settings map[string]string `json:"settings"`
	}
	// passwordRequest 是修改管理密码的请求。
	passwordRequest struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
)

// resolve 返回本次请求的目标并发（规范名优先，回退到别名）。
//
// 两个字段名都接受，是为了兼容不同版本的调用方；
// 但**不接受 0**——否则「字段名写错」会被静默当成「把并发调到 0」。
func (r concurrencyRequest) resolve() int {
	if r.TargetConcurrency > 0 {
		return r.TargetConcurrency
	}
	return r.Target
}

// registerBrowserRoutes 注册浏览器侧 REST 端点与 SSE。
func (m *Master) registerBrowserRoutes(mux *http.ServeMux) {
	// 无需鉴权
	mux.HandleFunc("POST "+protocol.APIPrefix+"/auth/login", m.handleLogin)
	mux.HandleFunc("POST "+protocol.APIPrefix+"/auth/logout", m.handleLogout)
	mux.HandleFunc("GET "+protocol.APIPrefix+"/auth/session", m.handleSession)

	// guard 包装需要有效会话的处理器。
	guard := func(fn http.HandlerFunc) http.Handler { return m.webui.RequireAuth(fn) }

	mux.Handle("GET "+protocol.APIPrefix+"/version", guard(m.handleVersion))
	mux.Handle("POST "+protocol.APIPrefix+"/scripts", guard(m.handleRunScript))
	mux.Handle("GET "+protocol.APIPrefix+"/slaves", guard(m.handleListSlaves))
	mux.Handle("POST "+protocol.APIPrefix+"/slaves/{id}/trust", guard(m.handleTrustSlave))
	mux.Handle("DELETE "+protocol.APIPrefix+"/slaves/{id}", guard(m.handleRevokeSlave))
	mux.Handle("DELETE "+protocol.APIPrefix+"/slaves/{id}/purge", guard(m.handlePurgeSlave))
	mux.Handle("POST "+protocol.APIPrefix+"/slaves/{id}/weight", guard(m.handleSetWeight))
	mux.Handle("POST "+protocol.APIPrefix+"/slaves/{id}/name", guard(m.handleSetSlaveName))
	mux.Handle("POST "+protocol.APIPrefix+"/slaves/{id}/settings", guard(m.handleSetSlaveSettings))
	mux.Handle("POST "+protocol.APIPrefix+"/slaves/weights/even", guard(m.handleEvenWeights))

	mux.Handle("GET "+protocol.APIPrefix+"/credentials", guard(m.handleListCredentials))
	mux.Handle("POST "+protocol.APIPrefix+"/credentials", guard(m.handleSaveCredential))
	mux.Handle("DELETE "+protocol.APIPrefix+"/credentials/{id}", guard(m.handleDeleteCredential))

	mux.Handle("GET "+protocol.APIPrefix+"/targets", guard(m.handleListTargets))
	mux.Handle("POST "+protocol.APIPrefix+"/targets/test", guard(m.handleTestTarget))
	mux.Handle("POST "+protocol.APIPrefix+"/targets", guard(m.handleSaveTarget))
	mux.Handle("DELETE "+protocol.APIPrefix+"/targets/{id}", guard(m.handleDeleteTarget))

	mux.Handle("POST "+protocol.APIPrefix+"/tasks/generic", guard(m.handleCreateGenericTask))
	mux.Handle("POST "+protocol.APIPrefix+"/tasks/probe", guard(m.handleCreateProbeTask))
	mux.Handle("POST "+protocol.APIPrefix+"/tasks/baseline", guard(m.handleCreateBaselineTask))
	mux.Handle("POST "+protocol.APIPrefix+"/tasks/{id}/concurrency", guard(m.handleSetConcurrency))
	mux.Handle("POST "+protocol.APIPrefix+"/tasks/{id}/stop", guard(m.handleStopTask))
	mux.Handle("POST "+protocol.APIPrefix+"/tasks/{id}/abort", guard(m.handleAbortTask))
	mux.Handle("GET "+protocol.APIPrefix+"/tasks", guard(m.handleListTasks))
	mux.Handle("GET "+protocol.APIPrefix+"/tasks/active", guard(m.handleListActiveTasks))
	mux.Handle("GET "+protocol.APIPrefix+"/tasks/{id}", guard(m.handleGetTask))
	mux.Handle("GET "+protocol.APIPrefix+"/tasks/{id}/samples", guard(m.handleTaskSamples))
	mux.Handle("GET "+protocol.APIPrefix+"/tasks/{id}/requests", guard(m.handleTaskRequests))
	mux.Handle("DELETE "+protocol.APIPrefix+"/tasks/{id}", guard(m.handleDeleteTask))

	mux.Handle("GET "+protocol.APIPrefix+"/maven/settings", guard(m.handleGetMavenSettings))
	mux.Handle("POST "+protocol.APIPrefix+"/maven/settings", guard(m.handleSaveMavenSettings))

	mux.Handle("GET "+protocol.APIPrefix+"/maven/recordings", guard(m.handleListMavenRecordings))
	mux.Handle("POST "+protocol.APIPrefix+"/maven/recordings", guard(m.handleCreateMavenRecording))
	mux.Handle("POST "+protocol.APIPrefix+"/maven/recordings/import", guard(m.handleImportMavenRecording))
	mux.Handle("GET "+protocol.APIPrefix+"/maven/recordings/{id}", guard(m.handleGetMavenRecording))
	mux.Handle("GET "+protocol.APIPrefix+"/maven/recordings/{id}/export", guard(m.handleExportMavenRecording))
	mux.Handle("DELETE "+protocol.APIPrefix+"/maven/recordings/{id}", guard(m.handleDeleteMavenRecording))
	mux.Handle("POST "+protocol.APIPrefix+"/maven/tasks", guard(m.handleCreateMavenTask))

	artifactPrefix := protocol.APIPrefix + "/artifacts/{tool}"
	mux.Handle("GET "+artifactPrefix+"/recordings", guard(m.handleListArtifactRecordings))
	mux.Handle("POST "+artifactPrefix+"/recordings", guard(m.handleCreateArtifactRecording))
	mux.Handle("POST "+artifactPrefix+"/recordings/import", guard(m.handleImportArtifactRecording))
	mux.Handle("GET "+artifactPrefix+"/recordings/{id}", guard(m.handleGetArtifactRecording))
	mux.Handle("GET "+artifactPrefix+"/recordings/{id}/export", guard(m.handleExportArtifactRecording))
	mux.Handle("DELETE "+artifactPrefix+"/recordings/{id}", guard(m.handleDeleteArtifactRecording))
	mux.Handle("POST "+artifactPrefix+"/tasks", guard(m.handleCreateArtifactTask))

	mux.Handle("GET "+protocol.APIPrefix+"/settings", guard(m.handleGetSettings))
	mux.Handle("PUT "+protocol.APIPrefix+"/settings", guard(m.handlePutSettings))
	mux.Handle("POST "+protocol.APIPrefix+"/settings/cleanup", guard(m.handleCleanupData))
	mux.Handle("POST "+protocol.APIPrefix+"/settings/cleanup-files", guard(m.handleCleanupSlaveFiles))
	mux.Handle("POST "+protocol.APIPrefix+"/settings/password", guard(m.handleChangePassword))

	mux.Handle("GET "+protocol.APIPrefix+"/bootstrap", guard(m.handleGetBootstrap))
	mux.Handle("POST "+protocol.APIPrefix+"/bootstrap/rotate", guard(m.handleRotateBootstrap))

	mux.Handle("GET "+protocol.APIPrefix+"/stream", guard(m.handleStream))

	// 静态资源与 SPA 兜底
	mux.Handle("/", m.webui)
}

// handleLogin 校验管理密码并签发会话 Cookie。
func (m *Master) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if !m.store.VerifyPassword(req.Password) {
		writeError(w, protocol.StatusUnauthorized, protocol.ErrInvalidToken, "密码错误")
		return
	}
	m.sessions.Issue(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSession 返回当前会话状态。
func (m *Master) handleSession(w http.ResponseWriter, r *http.Request) {
	if !m.sessions.Validate(r) {
		writeError(w, protocol.StatusUnauthorized, protocol.ErrInvalidToken, "未登录")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
}

// handleLogout 清除浏览器会话。
func (m *Master) handleLogout(w http.ResponseWriter, r *http.Request) {
	m.sessions.Clear(w)
	w.WriteHeader(http.StatusNoContent)
}

// handleListSlaves 返回 slave 列表。
func (m *Master) handleListSlaves(w http.ResponseWriter, r *http.Request) {
	m.registry.RefreshOnline()
	writeJSON(w, http.StatusOK, m.registry.List())
}

// handleTrustSlave 信任 slave。
func (m *Master) handleTrustSlave(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := m.registry.Trust(id); err != nil {
		m.writeSlaveError(w, err)
		return
	}
	m.events.Publish(EventSlaves, m.registry.List())
	w.WriteHeader(http.StatusNoContent)
}

// handleRevokeSlave 吊销 slave。
func (m *Master) handleRevokeSlave(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := m.registry.Revoke(id); err != nil {
		m.writeSlaveError(w, err)
		return
	}
	m.events.Publish(EventSlaves, m.registry.List())
	w.WriteHeader(http.StatusNoContent)
}

// handlePurgeSlave 彻底删除一个已吊销的 slave（从列表与注册表移除）。
func (m *Master) handlePurgeSlave(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := m.registry.Purge(id); err != nil {
		switch {
		case errors.Is(err, ErrSlaveNotRevoked):
			writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		case errors.Is(err, ErrSlaveNotFound):
			writeError(w, protocol.StatusNotFound, protocol.ErrUnknownSlave, "slave 不存在")
		default:
			writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		}
		return
	}
	m.sched.SetWeight(id, 0)
	m.events.Publish(EventSlaves, m.registry.List())
	w.WriteHeader(http.StatusNoContent)
}

// handleSetWeight 设置 slave 权重。
func (m *Master) handleSetWeight(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req weightRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if err := m.registry.SetWeight(id, req.Weight); err != nil {
		m.writeSlaveError(w, err)
		return
	}
	m.sched.SetWeight(id, req.Weight)
	// 运行中改权重：立即按新权重重新分配并下发 target 指令，否则要等下一次操作才生效。
	m.tasks.Rebalance()
	w.WriteHeader(http.StatusNoContent)
}

// handleSetSlaveName 设置 slave 的用户自定义名称（图表图例显示用）。
func (m *Master) handleSetSlaveName(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req slaveNameRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if err := m.registry.SetName(id, req.Name); err != nil {
		m.writeSlaveError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleSetSlaveSettings 设置 slave 本地参数。
func (m *Master) handleSetSlaveSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req slaveSettingsRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if err := m.registry.SetSettings(id, req.BandwidthLimitBps, req.DiskWatermark); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleEvenWeights 一键均分权重。
func (m *Master) handleEvenWeights(w http.ResponseWriter, r *http.Request) {
	var req evenWeightsRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	ids := req.SlaveIDs
	if len(ids) == 0 {
		for _, rt := range m.registry.List() {
			ids = append(ids, rt.ID)
		}
	}
	if err := m.registry.EvenWeights(ids); err != nil {
		m.writeSlaveError(w, err)
		return
	}
	for _, id := range ids {
		m.sched.SetWeight(id, 1)
	}
	m.tasks.Rebalance()
	w.WriteHeader(http.StatusNoContent)
}

// handleListCredentials 返回凭据列表（只含掩码）。
func (m *Master) handleListCredentials(w http.ResponseWriter, r *http.Request) {
	rows, err := m.store.ListCredentials()
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	out := make([]storage.CredentialView, 0, len(rows))
	for _, row := range rows {
		plain := ""
		if m.keyring != nil {
			if decrypted, err := m.keyring.Decrypt(row.SecretCT, row.SecretNonce); err == nil {
				plain = string(decrypted)
			}
		}
		out = append(out, row.View(plain))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleSaveCredential 创建或更新凭据。
func (m *Master) handleSaveCredential(w http.ResponseWriter, r *http.Request) {
	var req credentialRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if req.Name == "" || req.Kind == "" {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "名称与类型不能为空")
		return
	}
	if m.keyring == nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, "凭据加密不可用")
		return
	}
	ct, nonce, err := m.keyring.Encrypt([]byte(req.Secret))
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	id, err := newEntityID("cred")
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	now := time.Now().UTC()
	row := storage.CredentialRow{
		ID: id, Name: req.Name, Kind: req.Kind, Username: req.Username,
		SecretCT: ct, SecretNonce: nonce, CreatedAt: now, UpdatedAt: now,
	}
	if err := m.store.UpsertCredential(row); err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, row.View(req.Secret))
}

// handleDeleteCredential 删除凭据。
func (m *Master) handleDeleteCredential(w http.ResponseWriter, r *http.Request) {
	if err := m.store.DeleteCredential(r.PathValue("id")); err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleListTargets 返回目标列表。
func (m *Master) handleListTargets(w http.ResponseWriter, r *http.Request) {
	rows, err := m.store.ListTargets()
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// handleSaveTarget 创建或更新目标。
func (m *Master) handleSaveTarget(w http.ResponseWriter, r *http.Request) {
	var req targetRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if req.Name == "" || req.BaseURL == "" {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "名称与地址不能为空")
		return
	}
	id, err := newEntityID("tgt")
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	now := time.Now().UTC()
	// 目标地址统一存「不含 /artifactory」的形式（压测时再补回），
	// 这样同一台 Artifactory 的多个上下文根能复用同一个目标。
	row := storage.TargetRow{
		ID: id, Name: req.Name, BaseURL: scenario.NormalizeArtifactoryBase(req.BaseURL), RepoPath: req.RepoPath,
		CredentialID: req.CredentialID, CreatedAt: now, UpdatedAt: now,
	}
	if err := m.store.UpsertTarget(row); err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, row)
}

// handleTestTarget 测试目标连通性。
//
// 探测 Artifactory 的 /api/system/ping（轻量、无副作用），
// 返回状态码、耗时与响应片段，便于在保存目标前确认地址与凭据是否正确。
func (m *Master) handleTestTarget(w http.ResponseWriter, r *http.Request) {
	var req targetTestRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if req.BaseURL == "" {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "地址不能为空")
		return
	}
	ctxPath := req.ContextPath
	if ctxPath == "" {
		ctxPath = "/api/system/ping"
	}
	probeURL := joinContextPath(scenario.ArtifactoryBase(req.BaseURL), ctxPath)

	// 凭据：请求里指定的优先；没指定则用目标记录里的。
	credID := req.CredentialID
	if credID == "" {
		if tgt, err := m.store.GetTarget(req.TargetID); err == nil {
			credID = tgt.CredentialID
		}
	}
	header := http.Header{}
	if credID != "" && m.keyring != nil {
		cred, err := m.store.GetCredential(credID)
		if err != nil {
			writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "凭据不存在")
			return
		}
		plain, err := m.keyring.Decrypt(cred.SecretCT, cred.SecretNonce)
		if err != nil {
			writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
			return
		}
		for k, v := range scenario.AuthHeaders(&scenario.Credential{
			Kind: cred.Kind, Username: cred.Username, Secret: string(plain),
		}) {
			header.Set(k, v)
		}
	}

	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, probeURL, nil)
	if err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "地址不合法: "+err.Error())
		return
	}
	for k, vs := range header {
		for _, v := range vs {
			httpReq.Header.Add(k, v)
		}
	}

	client := &http.Client{Timeout: 10 * time.Second}
	start := time.Now()
	resp, err := client.Do(httpReq)
	elapsed := time.Since(start)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"url":        probeURL,
			"error":      err.Error(),
			"elapsed_ms": float64(elapsed.Microseconds()) / 1000,
		})
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         resp.StatusCode < 400,
		"url":        probeURL,
		"status":     resp.StatusCode,
		"elapsed_ms": float64(elapsed.Microseconds()) / 1000,
		"body":       strings.TrimSpace(string(body)),
	})
}

// handleDeleteTarget 删除目标。
func (m *Master) handleDeleteTarget(w http.ResponseWriter, r *http.Request) {
	if err := m.store.DeleteTarget(r.PathValue("id")); err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCreateGenericTask 创建通用并发任务并启动。
func (m *Master) handleCreateGenericTask(w http.ResponseWriter, r *http.Request) {
	var req genericTaskRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	kind := req.Kind
	if kind == "" {
		kind = string(scenarioKindUpload)
	}
	if kind != string(scenarioKindUpload) && kind != string(scenarioKindDownload) && kind != string(scenarioKindMixed) {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "不支持的场景类型")
		return
	}
	if req.FileSize <= 0 || req.TargetConcurrency <= 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest,
			"file_size / target_concurrency 必须大于 0")
		return
	}
	// 文件数与槽位一一对应：未显式指定时直接取目标并发，避免用户再填一个无意义的值。
	if req.FileCount <= 0 {
		req.FileCount = req.TargetConcurrency
	}
	uniqueUpload := req.UploadMode == "unique" && kind == string(scenarioKindUpload)
	uniqueUploadPath := req.UniquePath && uniqueUpload
	// 目标地址与仓库路径的解析顺序：
	//   1. 选了目标 → 用目标的地址（补回 /artifactory 上下文根）与仓库路径；
	//   2. 没选目标 → 用表单里手填的地址（原样使用，不擅自加上下文根）。
	baseURL := req.BaseURL
	repoPath := req.RepoPath
	if req.TargetID != "" {
		tgt, err := m.store.GetTarget(req.TargetID)
		if err != nil {
			writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "目标不存在")
			return
		}
		baseURL = scenario.ArtifactoryBase(tgt.BaseURL)
		repoPath = tgt.RepoPath
		if req.CredentialID == "" {
			req.CredentialID = tgt.CredentialID
		}
	}
	spec := TaskSpec{
		Name:              req.Name,
		Kind:              kind,
		TargetID:          req.TargetID,
		CredentialID:      req.CredentialID,
		TargetConcurrency: req.TargetConcurrency,
		RampSeconds:       req.RampSeconds,
		FileSize:          req.FileSize,
		FileCount:         req.FileCount,
		UploadPercent:     req.UploadPercent,
		Scenario: protocol.ScenarioSpec{
			Kind:             kind,
			BaseURL:          baseURL,
			RepoPath:         repoPath,
			FileSize:         req.FileSize,
			FileCount:        req.FileCount,
			UploadPercent:    req.UploadPercent,
			UniqueUpload:     uniqueUpload,
			UniqueUploadPath: uniqueUploadPath,
		},
		UniqueUpload:     uniqueUpload,
		UniqueUploadPath: uniqueUploadPath,
	}
	m.createAndStartTask(w, spec)
}

// handleCreateProbeTask 创建 HTTP 拨测任务并启动。
func (m *Master) handleCreateProbeTask(w http.ResponseWriter, r *http.Request) {
	var req probeTaskRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if req.TargetConcurrency <= 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "target_concurrency 必须大于 0")
		return
	}
	method := req.Method
	if method == "" {
		method = "GET"
	}
	// URL 解析顺序：
	//   1. 选了目标 → 「目标地址（含 /artifactory）」+ 上下文根；
	//   2. 没选目标 → 用表单里手填的完整 URL。
	targetURL := req.URL
	if req.TargetID != "" {
		tgt, err := m.store.GetTarget(req.TargetID)
		if err != nil {
			writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "目标不存在")
			return
		}
		targetURL = joinContextPath(scenario.ArtifactoryBase(tgt.BaseURL), req.ContextPath)
		if req.CredentialID == "" {
			req.CredentialID = tgt.CredentialID
		}
	}
	if targetURL == "" {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "拨测地址不能为空")
		return
	}
	spec := TaskSpec{
		Name:              req.Name,
		Kind:              string(scenarioKindProbe),
		CredentialID:      req.CredentialID,
		TargetConcurrency: req.TargetConcurrency,
		RampSeconds:       req.RampSeconds,
		FileCount:         req.TargetConcurrency,
		Scenario: protocol.ScenarioSpec{
			Kind:          string(scenarioKindProbe),
			BaseURL:       targetURL,
			ProbeMethod:   method,
			ProbeHeaders:  req.Headers,
			ProbeBody:     req.Body,
			ProbeBodyType: req.BodyType,
			FileCount:     req.TargetConcurrency,
		},
	}
	m.createAndStartTask(w, spec)
}

// joinContextPath 把基础地址与上下文根拼成完整 URL。
//
// 上下文根可以带或不带前导斜杠；为空时只返回基础地址。
func joinContextPath(baseURL, contextPath string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	ctx := strings.TrimSpace(contextPath)
	if ctx == "" {
		return base
	}
	if !strings.HasPrefix(ctx, "/") {
		ctx = "/" + ctx
	}
	return base + ctx
}

// handleCreateBaselineTask 创建基线任务并启动。
func (m *Master) handleCreateBaselineTask(w http.ResponseWriter, r *http.Request) {
	var req baselineTaskRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if len(req.Targets) == 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "至少需要一个目标")
		return
	}
	if req.FileSize <= 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "file_size 必须大于 0")
		return
	}
	hasCredential := req.CredentialID != ""
	for _, t := range req.Targets {
		if t.CredentialID != "" || t.TargetID != "" || t.Header["Authorization"] != "" {
			hasCredential = true
			break
		}
	}
	if !hasCredential {
		// 不静默：基线场景缺凭据会导致请求持续 401 并无限重试，任务永不收敛。
		slog.Warn("基线任务未配置凭据：若目标 Artifactory 需要鉴权，请求将持续 401/403 并无限重试",
			"name", req.Name, "targets", len(req.Targets))
	}
	spec := TaskSpec{
		Name:               req.Name,
		Kind:               string(scenarioKindBaseline),
		CredentialID:       req.CredentialID,
		RampSeconds:        req.RampSeconds,
		FileSize:           req.FileSize,
		BaselineTargets:    req.Targets,
		BaselineIterations: req.Iterations,
		TargetConcurrency:  1,
		// 基线场景需要一个可上传的文件：固定 1 个（各轮次复用同一内容）。
		FileCount: 1,
		Scenario: protocol.ScenarioSpec{
			Kind:               string(scenarioKindBaseline),
			BaselineTargets:    req.Targets,
			BaselineIterations: req.Iterations,
			FileSize:           req.FileSize,
			FileCount:          1,
		},
	}
	m.createAndStartTask(w, spec)
}

// createAndStartTask 创建任务并启动，统一处理错误。
func (m *Master) createAndStartTask(w http.ResponseWriter, spec TaskSpec) {
	// 一个 worker 同时只能执行一个任务：slave 收到新 start 会停掉上一个执行器。
	// 若后端不拦住，用户点「启动」会静默杀掉正在跑的任务（且旧任务仍显示 running）。
	// 这里统一拒绝，前端把错误提示出来，用户先停止再启动。
	if active, ok := m.tasks.Active(); ok {
		writeError(w, protocol.StatusConflict, protocol.ErrTaskRunning,
			"已有任务 "+active.ID+" 正在运行（"+active.Status+"），请先停止后再启动新任务")
		return
	}
	id, err := m.tasks.Create(spec)
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	// 先把上一任务未落库的采样点写入数据库，再启动新任务（Start 会重置聚合器）。
	m.flushSamples()
	if err := m.tasks.Start(id); err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": TaskStatusRunning})
}

// handleSetConcurrency 调整目标并发。
func (m *Master) handleSetConcurrency(w http.ResponseWriter, r *http.Request) {
	var req concurrencyRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	id := r.PathValue("id")
	target := req.resolve()
	if target <= 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest,
			"目标并发必须大于 0（字段名：target_concurrency，兼容别名 target）")
		return
	}
	if err := m.tasks.SetConcurrency(id, target, req.RampSeconds); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleStopTask 优雅停止任务。
func (m *Master) handleStopTask(w http.ResponseWriter, r *http.Request) {
	if err := m.tasks.Stop(r.PathValue("id")); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAbortTask 强制停止任务。
func (m *Master) handleAbortTask(w http.ResponseWriter, r *http.Request) {
	if err := m.tasks.Abort(r.PathValue("id")); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleListTasks 返回任务列表。
func (m *Master) handleListTasks(w http.ResponseWriter, r *http.Request) {
	rows, err := m.store.ListTasks(r.URL.Query().Get("status"), 200)
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// handleListActiveTasks 返回指定场景类型下运行中的任务。
//
// kind 参数必填：各测试类型页面只拉自己类型的任务，避免「拨测页看到并发压测的任务」。
func (m *Master) handleListActiveTasks(w http.ResponseWriter, r *http.Request) {
	// kind 可选：传入时按测试类型过滤（各页面自己的任务面板）；
	// 不传时返回全局运行中任务（单任务保护 / 提示用）。
	kind := r.URL.Query().Get("kind")
	rows, err := m.store.ListActiveTasksByKind(kind)
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	// 补上各 slave 的确认数（前端要显示「已确认 N 个 slave」）。
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		confirmed, timedOut := m.tasks.SlaveConfirmation(row.ID)
		out = append(out, map[string]any{
			"id":                 row.ID,
			"name":               row.Name,
			"kind":               row.Kind,
			"status":             row.Status,
			"target_concurrency": row.TargetConcurrency,
			"confirmed":          confirmed,
			"timed_out":          timedOut,
			"created_at":         row.CreatedAt,
			"started_at":         row.StartedAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleGetTask 返回任务详情与汇总。
func (m *Master) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	row, err := m.store.GetTask(id)
	if err != nil {
		writeError(w, protocol.StatusNotFound, protocol.ErrUnknownSlave, "任务不存在")
		return
	}
	out := map[string]any{"task": row}
	if summary, err := m.store.GetTaskSummary(id); err == nil {
		out["summary"] = summary
	}
	if slaves, err := m.store.ListTaskSummarySlaves(id); err == nil {
		out["slaves"] = slaves
	}
	// 运行中的任务还没有汇总，这里给出**实时计数**（尝试/完成/字节/并发），
	// 避免「任务在跑但 API 看不到进度」。
	//
	// master 重启后聚合器的 targets 映射会丢，目标并发以任务行为准。
	live := m.agg.Snapshot(id)
	live.TargetConcurrency = row.TargetConcurrency
	live.TaskKind = row.Kind
	out["live"] = live
	writeJSON(w, http.StatusOK, out)
}

// handleTaskSamples 返回任务的时序采样点。
func (m *Master) handleTaskSamples(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	since := time.Time{}
	if raw := r.URL.Query().Get("since"); raw != "" {
		if ts, err := time.Parse(time.RFC3339, raw); err == nil {
			since = ts
		}
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			limit = v
		}
	}
	rows, err := m.store.ListSamples(id, r.URL.Query().Get("slave_id"), since, limit)
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// handleTaskRequests 下载任务的请求明细 CSV（文件直接来自 master 数据目录）。
//
// 请求明细默认不记录；只有全局设置 request_log_enabled=1 时才会有数据。
func (m *Master) handleTaskRequests(w http.ResponseWriter, r *http.Request) {
	m.requestLogs.Serve(w, r, r.PathValue("id"))
}

// handleRunScript 下发 shell 脚本；不收集执行状态。
func (m *Master) handleRunScript(w http.ResponseWriter, r *http.Request) {
	var req scriptRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if strings.TrimSpace(req.Script) == "" {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "脚本不能为空")
		return
	}
	if len(req.Script) > 256<<10 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "脚本不能超过 256KB")
		return
	}
	if req.Target == "master" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", req.Script)
			out, err := cmd.CombinedOutput()
			if err != nil {
				slog.Warn("master 脚本执行失败", "err", err, "output", truncateString(string(out), 4096))
			} else {
				slog.Info("master 脚本执行完成", "output", truncateString(string(out), 4096))
			}
		}()
		writeJSON(w, http.StatusOK, map[string]any{"sent": 1, "skipped": 0})
		return
	}
	var ids []string
	if req.Target == "slave" {
		if req.SlaveID == "" {
			writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "必须指定 slave")
			return
		}
		ids = []string{req.SlaveID}
	} else {
		for _, rt := range m.registry.List() {
			if rt.State == string(protocol.SlaveStateTrusted) {
				ids = append(ids, rt.ID)
			}
		}
	}
	sent, skipped := m.tasks.BroadcastScript(ids, req.Script)
	writeJSON(w, http.StatusOK, map[string]any{"sent": sent, "skipped": skipped, "total": len(ids)})
}

func truncateString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// handleVersion 返回 master 二进制版本。
func (m *Master) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"version": m.cfg.Version})
}

// handleGetMavenSettings 返回 Maven settings.xml 的配置状态（不返回内容）。
func (m *Master) handleGetMavenSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.maven.SettingsInfo())
}

// handleSaveMavenSettings 上传/覆盖 settings.xml。
func (m *Master) handleSaveMavenSettings(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20+1))
	if err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "读取 settings.xml 失败")
		return
	}
	if err := m.maven.SaveSettings(raw); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleListMavenRecordings 返回录制列表。
func (m *Master) handleListMavenRecordings(w http.ResponseWriter, r *http.Request) {
	rows, err := m.maven.ListRecordings()
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// handleCreateMavenRecording 创建异步 Maven 录制。
func (m *Master) handleCreateMavenRecording(w http.ResponseWriter, r *http.Request) {
	var req mavenRecordingRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	var cred *protocol.CredentialSpec
	if req.CredentialID != "" && m.keyring != nil {
		if row, err := m.store.GetCredential(req.CredentialID); err == nil {
			if plain, err := m.keyring.Decrypt(row.SecretCT, row.SecretNonce); err == nil {
				cred = &protocol.CredentialSpec{Kind: row.Kind, Username: row.Username, Secret: string(plain)}
			}
		}
	}
	id, err := m.maven.StartRecording(r.Context(), req.Name, req.Domain, req.POM, req.GAVCs, req.Repo, cred)
	if err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "recording"})
}

// handleImportMavenRecording 导入 JSONL 请求文件。
func (m *Master) handleImportMavenRecording(w http.ResponseWriter, r *http.Request) {
	var req mavenImportRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	id, err := m.maven.ImportRecording(req.Name, req.Domain, []byte(req.Content))
	if err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "ready"})
}

// handleGetMavenRecording 返回一条录制的状态。
func (m *Master) handleGetMavenRecording(w http.ResponseWriter, r *http.Request) {
	rec, err := m.maven.GetRecording(r.PathValue("id"))
	if err != nil {
		writeError(w, protocol.StatusNotFound, protocol.ErrNotFound, "录制不存在")
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// handleExportMavenRecording 下载 JSONL 请求文件。
func (m *Master) handleExportMavenRecording(w http.ResponseWriter, r *http.Request) {
	path := m.maven.ExportPath(r.PathValue("id"))
	if path == "" {
		writeError(w, protocol.StatusNotFound, protocol.ErrNotFound, "录制不存在")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=leap-maven-%s.jsonl", r.PathValue("id")))
	http.ServeFile(w, r, path)
}

// handleDeleteMavenRecording 删除录制文件与元数据。
func (m *Master) handleDeleteMavenRecording(w http.ResponseWriter, r *http.Request) {
	if err := m.maven.DeleteRecording(r.PathValue("id")); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCreateMavenTask 用录制文件创建 Maven 压测任务。
func (m *Master) handleCreateMavenTask(w http.ResponseWriter, r *http.Request) {
	var req mavenTaskRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if req.TargetConcurrency <= 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "目标并发必须大于 0")
		return
	}
	rec, err := m.maven.GetRecording(req.RecordingID)
	if err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "录制不存在")
		return
	}
	if rec.Status != "ready" {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "录制尚未完成")
		return
	}
	lines, err := m.maven.ReadRequests(req.RecordingID)
	if err != nil || len(lines) == 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "录制中没有可回放请求")
		return
	}
	requests := make([]protocol.MavenRequest, 0, len(lines))
	for _, line := range lines {
		method, u, headers, err := m.maven.ParseMavenRequest(line)
		if err != nil {
			continue
		}
		requests = append(requests, protocol.MavenRequest{Method: method, URL: u, Headers: headers})
	}
	if len(requests) == 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "录制中没有有效的 GET/HEAD 请求")
		return
	}
	if req.RampSeconds < 0 {
		req.RampSeconds = 0
	}
	if req.Name == "" {
		req.Name = rec.Name
	}
	spec := TaskSpec{
		Name:              req.Name,
		Kind:              "maven",
		CredentialID:      req.CredentialID,
		TargetConcurrency: req.TargetConcurrency,
		RampSeconds:       req.RampSeconds,
		Scenario: protocol.ScenarioSpec{
			Kind:          "maven",
			MavenRequests: requests,
		},
	}
	m.createAndStartTask(w, spec)
}

// handleGetSettings 返回全局设置。
func (m *Master) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	all, err := m.store.AllSettings()
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	delete(all, "device_key")
	delete(all, "admin_password_hash")
	delete(all, "admin_password_salt")
	delete(all, "kek_salt")
	writeJSON(w, http.StatusOK, all)
}

// handlePutSettings 更新全局设置。
func (m *Master) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var req settingsRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	for key, value := range req.Settings {
		if err := m.store.SetSetting(key, value); err != nil {
			writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
			return
		}
	}
	// 热更新：把新设置立即下发给各 slave（如上报心跳间隔），
	// 否则改动要等到下一个任务启动才生效，看起来像「设置没起作用」。
	m.tasks.BroadcastSettings()
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteTask 删除任务（历史报告）及其关联数据。
func (m *Master) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// 运行中的任务不允许删除：必须先停止，否则会留下还在跑的 slave。
	if m.tasks.IsRunning(id) {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest,
			"任务正在运行，请先停止后再删除")
		return
	}
	if err := m.store.DeleteTask(id); err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	m.requestLogs.Remove(id)
	w.WriteHeader(http.StatusNoContent)
}

// handleCleanupData 清理历史数据。
//
// 按「保留天数」删除更早的任务（连同采样点与汇总）。
func (m *Master) handleCleanupData(w http.ResponseWriter, r *http.Request) {
	var req cleanupRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if req.KeepDays <= 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "保留天数必须大于 0")
		return
	}
	cutoff := time.Now().AddDate(0, 0, -req.KeepDays)

	deletedTasks, err := m.store.CleanupTasksBefore(cutoff)
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	var deletedSamples int64
	if req.IncludeSamples {
		// 采样点可能属于尚未删除的任务（保留期内），单独按时间清理。
		n, err := m.store.DeleteExpiredSamples(cutoff)
		if err != nil {
			writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
			return
		}
		deletedSamples = n
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted_tasks":   deletedTasks,
		"deleted_samples": deletedSamples,
		"cutoff":          cutoff.UTC(),
	})
}

// cleanupNodeResult 是单个 worker 的清理结果。
type cleanupNodeResult struct {
	SlaveID      string    `json:"slave_id"`
	Hostname     string    `json:"hostname"`
	FilesRemoved int64     `json:"files_removed"`
	BytesFreed   int64     `json:"bytes_freed"`
	Error        string    `json:"error,omitempty"`
	At           time.Time `json:"at"`
}

// cleanupFilesResponse 是清理 slave 本地文件的响应。
type cleanupFilesResponse struct {
	Sent    int                 `json:"sent"`
	Skipped int                 `json:"skipped"`
	Pending int                 `json:"pending"`
	Before  time.Time           `json:"before"`
	Results []cleanupNodeResult `json:"results"`
}

// handleCleanupSlaveFiles 向在线 worker 下发本地压测文件清理。
//
// 有任务运行时拒绝执行；下发后最多等待 15 秒收集节点结果，
// 未及时返回的节点计入 pending，不会阻塞页面太久。
func (m *Master) handleCleanupSlaveFiles(w http.ResponseWriter, r *http.Request) {
	var req cleanupFilesRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if req.KeepDays <= 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "保留天数必须大于 0")
		return
	}
	if req.KeepDays > 3650 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "保留天数不能超过 3650")
		return
	}
	if task, ok := m.tasks.Active(); ok {
		writeError(w, protocol.StatusConflict, protocol.ErrTaskRunning,
			"任务「"+task.Spec.Name+"」正在运行，请停止后再清理 slave 文件")
		return
	}

	m.registry.RefreshOnline()
	var workerIDs []string
	for _, rt := range m.registry.OnlineSlaves() {
		if rt.Role == string(protocol.SlaveRoleWorker) {
			workerIDs = append(workerIDs, rt.ID)
		}
	}
	if len(workerIDs) == 0 {
		writeError(w, protocol.StatusConflict, protocol.ErrBadRequest, "没有在线的压测节点")
		return
	}

	cleanupID := fmt.Sprintf("cln_%d", time.Now().UnixNano())
	cutoff := time.Now().UTC().AddDate(0, 0, -req.KeepDays)
	sent, skipped := m.tasks.BroadcastCleanup(workerIDs, cleanupID, cutoff)
	if sent == 0 {
		writeError(w, protocol.StatusConflict, protocol.ErrBadRequest,
			"压测节点当前都有待执行指令，请稍后再试")
		return
	}

	deadline := time.Now().Add(15 * time.Second)
	results := make([]cleanupNodeResult, 0, sent)
	seen := make(map[string]bool, sent)
	for {
		for _, id := range workerIDs {
			if seen[id] {
				continue
			}
			rt, ok := m.registry.Get(id)
			if !ok || rt.Cleanup == nil || rt.Cleanup.CleanupID != cleanupID {
				continue
			}
			seen[id] = true
			results = append(results, cleanupNodeResult{
				SlaveID:      id,
				Hostname:     rt.Hostname,
				FilesRemoved: rt.Cleanup.FilesRemoved,
				BytesFreed:   rt.Cleanup.BytesFreed,
				Error:        rt.Cleanup.Error,
				At:           rt.Cleanup.At,
			})
		}
		if len(results) >= sent || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	pending := sent - len(results)
	if pending < 0 {
		pending = 0
	}
	writeJSON(w, http.StatusOK, cleanupFilesResponse{
		Sent:    sent,
		Skipped: skipped,
		Pending: pending,
		Before:  cutoff,
		Results: results,
	})
}

// handleChangePassword 修改管理密码。
func (m *Master) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req passwordRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if !m.store.VerifyPassword(req.OldPassword) {
		writeError(w, protocol.StatusUnauthorized, protocol.ErrInvalidToken, "原密码错误")
		return
	}
	if len(req.NewPassword) < 8 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "新密码至少 8 位")
		return
	}
	if err := m.store.SetPassword(req.NewPassword); err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	m.sessions.Clear(w)
	w.WriteHeader(http.StatusNoContent)
}

// handleGetBootstrap 返回引导码。
func (m *Master) handleGetBootstrap(w http.ResponseWriter, r *http.Request) {
	token, err := m.store.EnsureBootstrapToken()
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bootstrap": token,
		"revoked":   m.store.IsBootstrapRevoked(),
	})
}

// handleRotateBootstrap 轮换引导码。
func (m *Master) handleRotateBootstrap(w http.ResponseWriter, r *http.Request) {
	token, err := m.store.RotateBootstrapToken()
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bootstrap": token})
}

// handleStream 是 SSE 实时推送端点。
func (m *Master) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, "当前服务器不支持流式响应")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	ch, cancel := m.events.Subscribe()
	defer cancel()

	// 首帧立即推送一次快照，避免前端空白等待。
	taskID := ""
	if task, ok := m.tasks.Active(); ok {
		taskID = task.ID
	}
	_, _ = w.Write(buildSSEFrame(EventMetrics, m.agg.Snapshot(taskID)))
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case frame, ok := <-ch:
			if !ok {
				return
			}
			if _, err := w.Write(frame); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// 场景类型常量（与 scenario 包保持一致，避免额外依赖）。
const (
	scenarioKindUpload   = "generic_upload"
	scenarioKindDownload = "generic_download"
	scenarioKindMixed    = "generic_mixed"
	scenarioKindProbe    = "http_probe"
	scenarioKindBaseline = "baseline"
)

// handleListArtifactRecordings 返回指定工具的录制列表。
func (m *Master) handleListArtifactRecordings(w http.ResponseWriter, r *http.Request) {
	tool := r.PathValue("tool")
	if !validArtifactTool(tool) {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "不支持的制品类型")
		return
	}
	rows, err := m.artifacts.ListRecordings(tool)
	if err != nil {
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
		return
	}
	if rows == nil {
		rows = []storage.ArtifactRecording{}
	}
	writeJSON(w, http.StatusOK, rows)
}

// handleCreateArtifactRecording 启动一次 Npm/Python/Docker 依赖录制。
func (m *Master) handleCreateArtifactRecording(w http.ResponseWriter, r *http.Request) {
	tool := r.PathValue("tool")
	if !validArtifactTool(tool) {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "不支持的制品类型")
		return
	}
	var req artifactStartRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	var cred *protocol.CredentialSpec
	if req.CredentialID != "" && m.keyring != nil {
		if row, err := m.store.GetCredential(req.CredentialID); err == nil {
			if plain, err := m.keyring.Decrypt(row.SecretCT, row.SecretNonce); err == nil {
				cred = &protocol.CredentialSpec{Kind: row.Kind, Username: row.Username, Secret: string(plain)}
			}
		}
	}
	id, err := m.artifacts.Start(r.Context(), artifactStartRequest{
		Tool: tool, Name: req.Name, Domain: req.Domain, Source: req.Source, Content: req.Content, CredentialID: req.CredentialID,
	}, cred)
	if err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "recording"})
}

// handleImportArtifactRecording 导入 JSONL 请求文件。
func (m *Master) handleImportArtifactRecording(w http.ResponseWriter, r *http.Request) {
	tool := r.PathValue("tool")
	var req artifactImportRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	id, err := m.artifacts.ImportRecording(tool, req.Name, req.Domain, req.Content)
	if err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "ready"})
}

// handleGetArtifactRecording 返回单条录制元数据。
func (m *Master) handleGetArtifactRecording(w http.ResponseWriter, r *http.Request) {
	rec, err := m.artifacts.GetRecording(r.PathValue("tool"), r.PathValue("id"))
	if err != nil {
		writeError(w, protocol.StatusNotFound, protocol.ErrNotFound, "录制不存在")
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// handleExportArtifactRecording 下载 JSONL 请求文件。
func (m *Master) handleExportArtifactRecording(w http.ResponseWriter, r *http.Request) {
	rec, err := m.artifacts.GetRecording(r.PathValue("tool"), r.PathValue("id"))
	if err != nil {
		writeError(w, protocol.StatusNotFound, protocol.ErrNotFound, "录制不存在")
		return
	}
	f, err := os.Open(rec.FilePath)
	if err != nil {
		writeError(w, protocol.StatusNotFound, protocol.ErrNotFound, "录制文件不存在")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=leap-%s-%s.jsonl", rec.Tool, rec.ID))
	_, _ = io.Copy(w, f)
}

// handleDeleteArtifactRecording 删除录制。
func (m *Master) handleDeleteArtifactRecording(w http.ResponseWriter, r *http.Request) {
	if err := m.artifacts.DeleteRecording(r.PathValue("tool"), r.PathValue("id")); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCreateArtifactTask 用录制回放启动 Npm/Python/Docker 压测。
func (m *Master) handleCreateArtifactTask(w http.ResponseWriter, r *http.Request) {
	tool := r.PathValue("tool")
	if !validArtifactTool(tool) {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "不支持的制品类型")
		return
	}
	var req artifactTaskRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if req.TargetConcurrency <= 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "目标并发必须大于 0")
		return
	}
	rec, err := m.artifacts.GetRecording(tool, req.RecordingID)
	if err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "录制不存在")
		return
	}
	if rec.Status != "ready" {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "录制尚未完成")
		return
	}
	lines, err := m.artifacts.ReadRequests(tool, req.RecordingID)
	if err != nil || len(lines) == 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "录制中没有可回放请求")
		return
	}
	requests := make([]protocol.MavenRequest, 0, len(lines))
	for _, line := range lines {
		method, u, headers, err := ParseArtifactRequest(line)
		if err != nil {
			continue
		}
		requests = append(requests, protocol.MavenRequest{Method: method, URL: u, Headers: headers})
	}
	if len(requests) == 0 {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "录制中没有有效的 GET/HEAD 请求")
		return
	}
	if req.RampSeconds < 0 {
		req.RampSeconds = 0
	}
	if req.Name == "" {
		req.Name = rec.Name
	}
	spec := TaskSpec{
		Name:              req.Name,
		Kind:              tool,
		CredentialID:      req.CredentialID,
		TargetConcurrency: req.TargetConcurrency,
		RampSeconds:       req.RampSeconds,
		Scenario: protocol.ScenarioSpec{
			Kind:          tool,
			MavenRequests: requests,
		},
	}
	m.createAndStartTask(w, spec)
}
