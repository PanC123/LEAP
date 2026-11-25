// Package protocol 定义 master 与 slave 之间的协议数据结构。
//
// 本包只依赖 internal/metrics，不含任何传输、HTTP、存储逻辑，
// 因此协议结构可以被独立测试与复用（见架构文档 §1.1 规则 1）。
package protocol

import (
	"encoding/json"
	"io"
	"time"
)

const (
	// Version 是协议版本号，slave 接入时上报；不兼容变更时递增。
	Version = 1
	// APIPrefix 是浏览器侧与 slave 侧 REST 共用的路径前缀。
	APIPrefix = "/api/v1"
)

// TimeFormat 是所有时间字段的统一序列化格式：RFC3339 UTC。
const TimeFormat = time.RFC3339

// SlaveState 是 slave 的接入状态。
type SlaveState string

const (
	// SlaveStatePending 已接入待人工确认：可连接、可上报基本信息，不可执行任务。
	SlaveStatePending SlaveState = "pending"
	// SlaveStateTrusted 已信任：可执行任务、参与聚合。
	SlaveStateTrusted SlaveState = "trusted"
	// SlaveStateRevoked 已吊销：拒绝一切请求。
	SlaveStateRevoked SlaveState = "revoked"
)

// SlaveRole 是 slave 的角色。
type SlaveRole string

const (
	// SlaveRoleWorker 压测节点。
	SlaveRoleWorker SlaveRole = "worker"
	// SlaveRoleMonitor 只采集 OS 指标。
	SlaveRoleMonitor SlaveRole = "monitor"
)

// LimitReason 是 slave 本地三项约束中「最紧的那一项」。
type LimitReason string

const (
	LimitNone      LimitReason = "none"
	LimitFiles     LimitReason = "files"     // 文件就绪数不足
	LimitDisk      LimitReason = "disk"      // 磁盘水位
	LimitBandwidth LimitReason = "bandwidth" // 带宽迟滞带
)

// WriteJSON 把 v 编码为 JSON 并写入 w。
func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// ReadJSON 从 r 解码 JSON 到 v。
//
// 刻意不使用 DisallowUnknownFields：协议需要向前兼容，
// 新版 master 下发的追加字段不应导致旧版 slave 解码失败。
func ReadJSON(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	return dec.Decode(v)
}

// NormalizeTime 把时间规整为 UTC，统一存储与比较口径。
func NormalizeTime(t time.Time) time.Time {
	return t.UTC()
}
