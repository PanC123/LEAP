package protocol

import "time"

// CommandType 是下发给 slave 的指令类型。
type CommandType string

const (
	CommandStart  CommandType = "start"  // 启动任务（含完整场景参数与凭据）
	CommandTarget CommandType = "target" // 仅调整目标并发 + 过渡时长
	CommandStop   CommandType = "stop"   // 优雅停止
	CommandAbort  CommandType = "abort"  // 强制停止（放弃在途请求）
	// CommandSettings 仅更新 slave 本地设置（上报间隔、带宽上限、磁盘水位），
	// 不影响正在运行的任务。
	CommandSettings CommandType = "settings"
	// CommandScript 下发给 slave 执行一段 shell 脚本（不收集执行状态）。
	CommandScript CommandType = "script"
	// CommandCleanup 下发给 slave 清理本地压测文件（按截止时间）。
	CommandCleanup CommandType = "cleanup"
)

// Command 是 master 下发给 slave 的指令。
type Command struct {
	Type     CommandType   `json:"type"`
	Version  uint64        `json:"version"` // 单调递增；slave 只接受比 CmdAck 大的版本
	TaskID   string        `json:"task_id"`
	IssuedAt time.Time     `json:"issued_at"`
	Target   int           `json:"target_concurrency"` // master 下发的配额（= 本 slave 的目标并发）
	RampSecs int           `json:"ramp_seconds"`       // 过渡时长（秒），全局固定
	Settings SlaveSettings `json:"settings"`
	Scenario ScenarioSpec  `json:"scenario"` // 仅 CommandStart 携带
	// Script 仅 CommandScript 携带。
	Script string `json:"script,omitempty"`
	// CleanupID 仅 CommandCleanup 携带；用于把 slave 的执行结果和本次请求对上。
	CleanupID string `json:"cleanup_id,omitempty"`
	// BeforeUnix 仅 CommandCleanup 携带；删除修改时间早于该 Unix 秒的文件。
	BeforeUnix int64 `json:"before_unix,omitempty"`
}

// SlaveSettings 是随指令下发的 slave 本地设置。
type SlaveSettings struct {
	BandwidthLimitBps uint64  `json:"bandwidth_limit_bps"` // 0 = 不限
	DiskWatermark     float64 `json:"disk_watermark"`      // 0.90
	ReportIntervalMs  int     `json:"report_interval_ms"`  // 默认 1000
	// RecordRequests 开启后 slave 上报每条请求明细（默认关闭，避免存储膨胀）。
	RecordRequests bool `json:"record_requests,omitempty"`
}

// ScenarioSpec 是场景参数的线上表示（master → slave）。
type ScenarioSpec struct {
	Kind               string            `json:"kind"` // generic_upload|generic_download|generic_mixed|http_probe|baseline
	BaseURL            string            `json:"base_url"`
	RepoPath           string            `json:"repo_path"`
	Credential         *CredentialSpec   `json:"credential,omitempty"`
	FileSize           int64             `json:"file_size"`
	FileCount          int               `json:"file_count"`
	UploadPercent      int               `json:"upload_percent"`               // 混合场景的上传并发占比
	UniqueUpload       bool              `json:"unique_upload,omitempty"`      // 流式生成每次唯一内容，避免 Artifactory 去重
	UniqueUploadPath   bool              `json:"unique_upload_path,omitempty"` // 每次请求生成独立对象路径，避免覆盖
	ProbeMethod        string            `json:"probe_method,omitempty"`
	ProbeHeaders       map[string]string `json:"probe_headers,omitempty"`
	ProbeBody          string            `json:"probe_body,omitempty"`
	ProbeBodyType      string            `json:"probe_body_type,omitempty"`
	BaselineTargets    []BaselineTarget  `json:"baseline_targets,omitempty"`
	BaselineIterations int               `json:"baseline_iterations,omitempty"`
	MavenRequests      []MavenRequest    `json:"maven_requests,omitempty"`
}

// MavenRequest 是下发给 slave 的一条 Maven 回放请求。
type MavenRequest struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

// CredentialSpec 是下发给 slave 的凭据明文（仅在本次传输中出现）。
type CredentialSpec struct {
	Kind     string `json:"kind"` // basic|apikey|token
	Username string `json:"username,omitempty"`
	Secret   string `json:"secret"` // 明文，仅在内存与本次传输中出现
}

// BaselineTarget 是基线测试的一个目标节点。
type BaselineTarget struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Repo string `json:"repo,omitempty"`
	// TargetID 是「已保存目标」的 ID（仅创建任务时使用）。
	// master 在下发前会用它解析出 URL / 仓库路径 / 凭据。
	TargetID string `json:"target_id,omitempty"`
	// CredentialID 是该目标单独的凭据 ID（可选）。
	// 为空时回落到任务级 CredentialID；已保存目标自带凭据时由 master 自动填入。
	CredentialID string `json:"credential_id,omitempty"`
	// Credential 是 master 解析后的凭据明文（仅在下发给 slave 的指令中出现）。
	Credential *CredentialSpec `json:"credential,omitempty"`
	// Header 是该目标专属的请求头（如各节点用不同账号时的 Authorization）。
	//
	// 优先级：Header > Credential > 任务级凭据。
	Header map[string]string `json:"header,omitempty"`
}

// PollRequest 是 slave 的长轮询请求。
type PollRequest struct {
	LastVersion uint64 `json:"last_version"`
	WaitSecs    int    `json:"wait_secs"` // 服务端最长挂起秒数，默认 25
}

// PollResponse 是 slave 的长轮询应答。
type PollResponse struct {
	State    string   `json:"state"`             // pending|trusted|revoked
	Command  *Command `json:"command,omitempty"` // 有新指令时立即返回
	WaitSecs int      `json:"wait_secs"`         // 建议的下次轮询等待秒数
}
