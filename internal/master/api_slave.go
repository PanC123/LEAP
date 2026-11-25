package master

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/PanC123/LEAP/internal/protocol"
)

// pollMaxWaitSecs 是长轮询的服务端最长挂起秒数。
const pollMaxWaitSecs = 25

// registerSlaveRoutes 注册 slave 侧 REST 端点。
//
// 这些端点用 Authorization: Bearer <token> 鉴权，与浏览器会话完全隔离。
func (m *Master) registerSlaveRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+protocol.APIPrefix+"/slaves/register", m.handleRegister)
	mux.HandleFunc("POST "+protocol.APIPrefix+"/slaves/{id}/report", m.handleReport)
	mux.HandleFunc("POST "+protocol.APIPrefix+"/slaves/{id}/task/poll", m.handlePoll)
	mux.HandleFunc("POST "+protocol.APIPrefix+"/slaves/{id}/stop/ack", m.handleStopAck)
}

// handleRegister 处理 slave 接入（引导码首次接入 / 专属 token 重连）。
func (m *Master) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req protocol.RegisterRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	token := bearerToken(r)

	var resp protocol.RegisterResponse
	var err error
	switch {
	case m.registry.IsBootstrapToken(token):
		resp, err = m.registry.RegisterByBootstrap(req)
	case token != "":
		resp, err = m.registry.RegisterByToken(req, token)
	default:
		writeError(w, protocol.StatusUnauthorized, protocol.ErrInvalidToken, "缺少凭据")
		return
	}
	if err != nil {
		m.writeSlaveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleReport 处理一拍上报。
func (m *Master) handleReport(w http.ResponseWriter, r *http.Request) {
	slaveID := r.PathValue("id")
	if !m.authorizeSlave(w, r, slaveID) {
		return
	}
	var rep protocol.ReportRequest
	if err := protocol.ReadJSON(r.Body, &rep); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if rep.SlaveID == "" {
		rep.SlaveID = slaveID
	}
	if rep.TaskID == "" {
		if task, ok := m.tasks.Active(); ok {
			rep.TaskID = task.ID
		}
	}
	m.agg.Ingest(rep)
	m.registry.MarkSeen(slaveID)
	if len(rep.Requests) > 0 && rep.TaskID != "" {
		if err := m.requestLogs.Append(rep.TaskID, slaveID, rep.Requests); err != nil {
			slog.Error("写入请求明细失败", "task_id", rep.TaskID, "slave_id", slaveID,
				"rows", len(rep.Requests), "err", err)
		}
	}

	_, state, _ := m.registry.Authenticate(bearerToken(r))
	writeJSON(w, http.StatusOK, protocol.ReportResponse{Accepted: true, State: state})
}

// handlePoll 处理长轮询拉指令。
func (m *Master) handlePoll(w http.ResponseWriter, r *http.Request) {
	slaveID := r.PathValue("id")
	if !m.authorizeSlave(w, r, slaveID) {
		return
	}
	var req protocol.PollRequest
	if err := protocol.ReadJSON(r.Body, &req); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	waitSecs := req.WaitSecs
	if waitSecs <= 0 || waitSecs > pollMaxWaitSecs {
		waitSecs = pollMaxWaitSecs
	}

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(waitSecs)*time.Second)
	defer cancel()

	cmd, ok := m.tasks.WaitCommand(ctx, slaveID, req.LastVersion, time.Duration(waitSecs)*time.Second)
	_, state, _ := m.registry.Authenticate(bearerToken(r))
	resp := protocol.PollResponse{State: state, WaitSecs: waitSecs}
	if ok {
		resp.Command = cmd
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleStopAck 处理停止确认。
func (m *Master) handleStopAck(w http.ResponseWriter, r *http.Request) {
	slaveID := r.PathValue("id")
	if !m.authorizeSlave(w, r, slaveID) {
		return
	}
	var ack protocol.StopAckRequest
	if err := protocol.ReadJSON(r.Body, &ack); err != nil {
		writeError(w, protocol.StatusBadRequest, protocol.ErrBadRequest, "请求体解析失败")
		return
	}
	if ack.Final != nil {
		if ack.Final.SlaveID == "" {
			ack.Final.SlaveID = slaveID
		}
		m.agg.Ingest(*ack.Final)
		m.registry.MarkSeen(slaveID)
	}
	if err := m.tasks.ConfirmStop(ack.TaskID, slaveID, ack.Final); err != nil {
		slog.Warn("记录停止确认失败", "task_id", ack.TaskID, "slave_id", slaveID, "err", err)
	}
	writeJSON(w, http.StatusOK, protocol.StopAckResponse{Accepted: true})
}

// authorizeSlave 校验 slave 的 Bearer token，返回 false 表示已写出错误响应。
func (m *Master) authorizeSlave(w http.ResponseWriter, r *http.Request, slaveID string) bool {
	token := bearerToken(r)
	if token == "" {
		writeError(w, protocol.StatusUnauthorized, protocol.ErrInvalidToken, "缺少凭据")
		return false
	}
	id, state, ok := m.registry.Authenticate(token)
	if !ok {
		writeError(w, protocol.StatusUnauthorized, protocol.ErrInvalidToken, "token 无效")
		return false
	}
	if id != slaveID {
		writeError(w, protocol.StatusForbidden, protocol.ErrInvalidToken, "token 与 slave 不匹配")
		return false
	}
	if state == string(protocol.SlaveStateRevoked) {
		writeError(w, protocol.StatusForbidden, protocol.ErrRevoked, "slave 已被吊销")
		return false
	}
	return true
}

// writeSlaveError 把 slave 侧错误转换为 HTTP 响应。
func (m *Master) writeSlaveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrSlaveNotFound):
		writeError(w, protocol.StatusUnauthorized, protocol.ErrInvalidToken, "token 无效")
	case errors.Is(err, ErrSlaveRevoked):
		writeError(w, protocol.StatusForbidden, protocol.ErrRevoked, "slave 已被吊销")
	default:
		writeError(w, protocol.StatusInternal, protocol.ErrInternal, err.Error())
	}
}

// bearerToken 提取 Authorization 头中的 Bearer token。
func bearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	if header == "" {
		return ""
	}
	if len(header) > 7 && strings.EqualFold(header[:7], "Bearer ") {
		return strings.TrimSpace(header[7:])
	}
	return strings.TrimSpace(header)
}

// writeJSON 输出 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = protocol.WriteJSON(w, v)
}

// writeError 输出统一格式的错误响应。
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = protocol.WriteJSON(w, protocol.NewErrorBody(code, message))
}
