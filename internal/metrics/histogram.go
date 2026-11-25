package metrics

import (
	"errors"
	"fmt"
	"sync"

	hdrhistogram "github.com/HdrHistogram/hdrhistogram-go"
)

// Histogram 配置：master 与 slave 必须使用同一组常量，否则 Merge 的分位会有偏差。
//
// 这些常量**禁止**做成可配置项（架构文档 §2.2 实现约束）。
const (
	HistLowestTrackable    int64 = 1_000      // 1ms（单位：微秒）
	HistHighestTrackable   int64 = 60_000_000 // 60s
	HistSignificantFigures int   = 3
)

// ErrNilHistogram 表示目标 histogram 为 nil。
var ErrNilHistogram = errors.New("目标 histogram 为 nil")

// Histogram 封装 hdrhistogram，提供「差量上传 + 全局累加」能力。
//
// 内部维护两个 histogram：
//   - h：累计值，用于对外提供分位数快照；
//   - d：增量值，用于生成上报用的差量编码。
type Histogram struct {
	mu sync.Mutex
	h  *hdrhistogram.Histogram
	d  *hdrhistogram.Histogram
}

// NewHistogram 用固定的配置常量创建 histogram。
func NewHistogram() *Histogram {
	return &Histogram{
		h: hdrhistogram.New(HistLowestTrackable, HistHighestTrackable, HistSignificantFigures),
		d: hdrhistogram.New(HistLowestTrackable, HistHighestTrackable, HistSignificantFigures),
	}
}

// Record 记录一次尝试的响应时间（单位：微秒）。
//
// 超出可跟踪范围的值会被夹到边界，避免 RecordValue 返回错误。
func (h *Histogram) Record(vMicros int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v := clampValue(vMicros)
	// 夹取后 RecordValue 不会返回错误，此处显式忽略。
	_ = h.h.RecordValue(v)
	_ = h.d.RecordValue(v)
}

// Reset 清空 histogram（累计值 + 增量游标）。
//
// 用于「任务开始时重置延迟统计」——否则分位数会是跨任务的混合值。
func (h *Histogram) Reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.h = hdrhistogram.New(HistLowestTrackable, HistHighestTrackable, HistSignificantFigures)
	h.d = hdrhistogram.New(HistLowestTrackable, HistHighestTrackable, HistSignificantFigures)
}

// TotalCount 返回累计记录数。
func (h *Histogram) TotalCount() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return uint64(h.h.TotalCount())
}

// Snapshot 返回累计分位数快照（毫秒）。
func (h *Histogram) Snapshot() LatencySnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.h.TotalCount() == 0 {
		return LatencySnapshot{}
	}
	return LatencySnapshot{
		Count: uint64(h.h.TotalCount()),
		P50:   microsToMillis(h.h.ValueAtQuantile(50)),
		P95:   microsToMillis(h.h.ValueAtQuantile(95)),
		P99:   microsToMillis(h.h.ValueAtQuantile(99)),
		P999:  microsToMillis(h.h.ValueAtQuantile(99.9)),
		Max:   microsToMillis(h.h.Max()),
	}
}

// Delta 把「上次 Delta 之后」的新增计数编码为 V2 压缩 base64，并清零增量。
//
// 返回的 count 是本次差量包含的记录数；无新增时返回空串与 0。
func (h *Histogram) Delta() (encoded string, count uint64, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	count = uint64(h.d.TotalCount())
	if count == 0 {
		return "", 0, nil
	}
	buf, err := h.d.Encode(hdrhistogram.V2CompressedEncodingCookieBase)
	if err != nil {
		return "", 0, fmt.Errorf("编码 histogram 差量失败: %w", err)
	}
	h.d.Reset()
	// hdrhistogram.Encode 返回的已是 base64 字符串，可直接作为线路格式。
	return string(buf), count, nil
}

// MergeEncoded 解码 encoded 并把其中的计数累加到 dst。
//
// 解码失败（非法 base64 / 非法编码）时返回错误，绝不 panic。
// 若两侧 histogram 配置不一致导致合并丢记录，也会返回错误以便报警。
func MergeEncoded(dst *Histogram, encoded string) error {
	if dst == nil {
		return ErrNilHistogram
	}
	if encoded == "" {
		return nil
	}
	// hdrhistogram.Decode 内部会先做 base64 解码，非法 base64 会在这里返回错误。
	tmp, err := hdrhistogram.Decode([]byte(encoded))
	if err != nil {
		return fmt.Errorf("解码 histogram 差量失败: %w", err)
	}
	dst.mu.Lock()
	defer dst.mu.Unlock()
	if dropped := dst.h.Merge(tmp); dropped > 0 {
		return fmt.Errorf("histogram 配置不一致，合并丢弃了 %d 条记录", dropped)
	}
	return nil
}

// clampValue 把取值夹到 histogram 可跟踪范围内。
func clampValue(v int64) int64 {
	if v < HistLowestTrackable {
		return HistLowestTrackable
	}
	if v > HistHighestTrackable {
		return HistHighestTrackable
	}
	return v
}

// microsToMillis 把微秒转换为毫秒。
func microsToMillis(v int64) float64 {
	return float64(v) / 1000.0
}
