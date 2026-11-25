package protocol

// 错误码常量（字符串枚举），同时作为 HTTP 响应体中 error.code 的取值。
const (
	ErrInvalidToken = "invalid_token"  // 401
	ErrUnknownSlave = "unknown_slave"  // 404
	ErrNotFound     = "not_found"      // 404
	ErrRevoked      = "revoked"        // 403
	ErrNotTrusted   = "not_trusted"    // 403（pending 不接受指令）
	ErrBadRequest   = "bad_request"    // 400
	ErrTaskRunning  = "task_running"   // 409（已有任务在跑，不能并行启动）
	ErrInternal     = "internal_error" // 500
)

// HTTP 状态码常量。
//
// 这里刻意使用字面量而不是 net/http 的常量，
// 以保持 internal/protocol 不依赖任何 HTTP 包（架构文档 §1.1 规则 1）。
const (
	StatusBadRequest   = 400
	StatusUnauthorized = 401
	StatusForbidden    = 403
	StatusNotFound     = 404
	StatusConflict     = 409
	StatusInternal     = 500
)

// StatusForCode 返回错误码对应的 HTTP 状态码；未知错误码一律按 500 处理。
func StatusForCode(code string) int {
	switch code {
	case ErrBadRequest:
		return StatusBadRequest
	case ErrInvalidToken:
		return StatusUnauthorized
	case ErrRevoked, ErrNotTrusted:
		return StatusForbidden
	case ErrUnknownSlave:
		return StatusNotFound
	case ErrTaskRunning:
		return StatusConflict
	default:
		return StatusInternal
	}
}

// ErrorDetail 是错误响应体的明细部分。
type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ErrorBody 是统一的 HTTP 错误响应体：
//
//	{ "error": { "code": "not_trusted", "message": "slave 尚未被信任" } }
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

// NewErrorBody 构造统一错误响应体。
func NewErrorBody(code, message string) ErrorBody {
	return ErrorBody{Error: ErrorDetail{Code: code, Message: message}}
}
