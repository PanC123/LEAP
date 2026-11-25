package limiter

// 磁盘水位相关的默认参数。
const (
	// DefaultDiskWatermark 是默认磁盘水位（90%）。
	DefaultDiskWatermark = 0.90
)

// DiskInput 是磁盘约束的输入。
type DiskInput struct {
	TotalBytes uint64
	UsedBytes  uint64
	Watermark  float64 // 0.90
	FileSize   int64
	FilesReady int
}

// DiskCap 返回磁盘约束下的并发上限与还能再生成的文件数。
//
// 公式（D-11）：
//
//	allowedUsed   = TotalBytes × Watermark
//	headroomBytes = max(0, allowedUsed - UsedBytes)
//	canGenerate   = headroomBytes / FileSize
//	diskCap       = FilesReady + canGenerate
//
// 注意：文件就绪数与「还能再生成数」是**加法关系**（已有的 + 还能生成的），
// 不是取小——这是对共识 §7.8 原式的修正。
func DiskCap(in DiskInput) (cap int, canGenerate int) {
	allowedUsed := uint64(float64(in.TotalBytes) * in.Watermark)
	headroom := uint64(0)
	if allowedUsed > in.UsedBytes {
		headroom = allowedUsed - in.UsedBytes
	}
	if in.FileSize > 0 {
		canGenerate = int(headroom / uint64(in.FileSize))
	}
	return in.FilesReady + canGenerate, canGenerate
}
