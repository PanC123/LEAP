package protocol

// StopAckRequest 是 slave 对「停止」指令的确认，携带最终一轮完整指标。
type StopAckRequest struct {
	Version uint64         `json:"version"`
	TaskID  string         `json:"task_id"`
	Final   *ReportRequest `json:"final"`   // 最终一轮的完整指标
	Aborted bool           `json:"aborted"` // 是否为强制停止
}

// StopAckResponse 是停止确认的应答。
type StopAckResponse struct {
	Accepted bool `json:"accepted"`
}
