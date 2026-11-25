package protocol

// RegisterRequest 是 slave 每次（重）连接时的第一条请求。
// 凭据放在 Authorization: Bearer <token> 头里：引导码或专属 token 均可。
type RegisterRequest struct {
	Hostname      string `json:"hostname"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	CPUCores      int    `json:"cpu_cores"`
	MemTotalBytes uint64 `json:"mem_total_bytes"`
	AgentVersion  string `json:"agent_version"`
	Role          string `json:"role"` // worker | monitor
}

// RegisterResponse 返回 slave 身份与专属 token。
// Token 仅在「引导码首次接入」时非空；后续用专属 token 接入时为空。
type RegisterResponse struct {
	SlaveID string `json:"slave_id"`
	Token   string `json:"token,omitempty"` // 专属 token，仅首次下发
	State   string `json:"state"`           // pending | trusted | revoked
	Version int    `json:"version"`
}
