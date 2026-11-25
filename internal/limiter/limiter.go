// Package limiter 实现 slave 本地执行的三项限流计算。
//
// 三项约束（文件就绪数、磁盘水位、带宽迟滞带）同层级：
// 它们只压低「并发能涨到多少」，不终止已在执行的任务。
//
// 本包是纯计算：不读 /proc、不碰网络，/proc 读数由 metrics/proc 注入，
// 因此可以独立单测（架构文档 §1.1 规则 4）。
package limiter

import "math"

// 受限原因的取值。与 protocol.LimitReason 的字面量保持一致
// （limiter 是叶子包，不反向依赖 protocol；一致性由 limiter_test.go 断言）。
const (
	ReasonNone      = "none"
	ReasonFiles     = "files"
	ReasonDisk      = "disk"
	ReasonBandwidth = "bandwidth"
)

// LocalInput 是本地上限计算的输入。
type LocalInput struct {
	Quota           int // master 下发的配额
	FilesReady      int
	DiskCap         int
	BandwidthCap    int // 带宽未锁定时为 math.MaxInt
	BandwidthLocked bool
}

// LocalResult 是本地上限与受限原因。
type LocalResult struct {
	Cap    int
	Reason string // none|files|disk|bandwidth
}

// ComputeLocalCap 计算本地上限 = min(配额, 文件就绪数, 磁盘上限, 带宽上限)。
//
// 受限原因取**最紧的那一项**；并列时按 files > disk > bandwidth 的优先级。
//
// 带宽未锁定时不构成约束，一律按不限处理；锁定时以「锁定瞬间的实际并发」为上限。
func ComputeLocalCap(in LocalInput) LocalResult {
	bwCap := in.BandwidthCap
	if !in.BandwidthLocked {
		bwCap = UnlimitedBandwidthCap()
	}

	cap := in.Quota
	reason := ReasonNone
	if in.FilesReady < cap {
		cap = in.FilesReady
		reason = ReasonFiles
	}
	if in.DiskCap < cap {
		cap = in.DiskCap
		reason = ReasonDisk
	}
	if bwCap < cap {
		cap = bwCap
		reason = ReasonBandwidth
	}
	if cap < 0 {
		cap = 0
	}
	return LocalResult{Cap: cap, Reason: reason}
}

// UnlimitedBandwidthCap 返回「带宽不限流」时的上限值。
func UnlimitedBandwidthCap() int { return math.MaxInt }
