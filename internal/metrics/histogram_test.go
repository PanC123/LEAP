package metrics

import (
	"encoding/base64"
	"math"
	"testing"
)

// TestHistogramDeltaAndMerge 验证「录 1000 个值 → Delta → MergeEncoded」后
// 两边计数一致、分位数误差 < 1%。
func TestHistogramDeltaAndMerge(t *testing.T) {
	src := NewHistogram()
	dst := NewHistogram()

	const n = 1000
	for i := 0; i < n; i++ {
		src.Record(int64(i+1) * 1000) // 1ms ~ 1000ms，单位微秒
	}

	encoded, count, err := src.Delta()
	if err != nil {
		t.Fatalf("Delta 失败: %v", err)
	}
	if count != n {
		t.Fatalf("Delta count = %d, 期望 %d", count, n)
	}
	if encoded == "" {
		t.Fatal("Delta 编码不应为空")
	}
	if err := MergeEncoded(dst, encoded); err != nil {
		t.Fatalf("MergeEncoded 失败: %v", err)
	}

	if got := src.TotalCount(); got != n {
		t.Errorf("源 TotalCount = %d, 期望 %d", got, n)
	}
	if got := dst.TotalCount(); got != n {
		t.Errorf("目标 TotalCount = %d, 期望 %d", got, n)
	}

	srcP99 := src.Snapshot().P99
	dstP99 := dst.Snapshot().P99
	if math.Abs(srcP99-dstP99) > srcP99*0.01 {
		t.Errorf("p99 误差过大: src=%.3f dst=%.3f", srcP99, dstP99)
	}
	if src.Snapshot().Count != dst.Snapshot().Count {
		t.Errorf("快照 count 不一致: src=%d dst=%d", src.Snapshot().Count, dst.Snapshot().Count)
	}
}

// TestHistogramConsecutiveDeltas 验证连续两次 Delta 的 count 之和 == 总记录数。
func TestHistogramConsecutiveDeltas(t *testing.T) {
	h := NewHistogram()
	for i := 0; i < 100; i++ {
		h.Record(5000)
	}
	_, first, err := h.Delta()
	if err != nil {
		t.Fatalf("第一次 Delta 失败: %v", err)
	}
	for i := 0; i < 250; i++ {
		h.Record(5000)
	}
	_, second, err := h.Delta()
	if err != nil {
		t.Fatalf("第二次 Delta 失败: %v", err)
	}
	if first+second != uint64(h.TotalCount()) {
		t.Errorf("两次 Delta count 之和 = %d, 期望等于总数 %d", first+second, h.TotalCount())
	}
}

// TestHistogramDeltaEmpty 验证无新增时 Delta 返回空串与 0，且合并空串是安全的。
func TestHistogramDeltaEmpty(t *testing.T) {
	h := NewHistogram()
	encoded, count, err := h.Delta()
	if err != nil {
		t.Fatalf("Delta 失败: %v", err)
	}
	if encoded != "" || count != 0 {
		t.Errorf("空差量应返回 (\"\", 0)，实际 (%q, %d)", encoded, count)
	}
	if err := MergeEncoded(NewHistogram(), encoded); err != nil {
		t.Errorf("合并空差量不应报错: %v", err)
	}
}

// TestMergeEncodedInvalidBase64 验证非法 base64 返回错误而不是 panic。
func TestMergeEncodedInvalidBase64(t *testing.T) {
	if err := MergeEncoded(NewHistogram(), "这不是合法的 base64!!!"); err == nil {
		t.Fatal("非法 base64 应返回错误")
	}
	if err := MergeEncoded(NewHistogram(), base64.StdEncoding.EncodeToString([]byte("garbage"))); err == nil {
		t.Fatal("非法 histogram 编码应返回错误")
	}
	if err := MergeEncoded(nil, "abc"); err == nil {
		t.Fatal("nil 目标应返回错误")
	}
}

// TestHistogramClamp 验证超出可跟踪范围的值被夹取，不丢记录。
func TestHistogramClamp(t *testing.T) {
	h := NewHistogram()
	h.Record(1)                    // 小于 1ms
	h.Record(HistHighestTrackable) // 上边界
	h.Record(HistHighestTrackable * 10)
	if got := h.TotalCount(); got != 3 {
		t.Errorf("TotalCount = %d, 期望 3", got)
	}
	snap := h.Snapshot()
	if snap.Count != 3 {
		t.Errorf("快照 count = %d, 期望 3", snap.Count)
	}
	if snap.Max < float64(HistHighestTrackable)/1000 || snap.Max > float64(HistHighestTrackable)/1000*1.001 {
		t.Errorf("Max = %f ms, 期望约 %f ms（桶对齐允许 0.1%% 误差）", snap.Max, float64(HistHighestTrackable)/1000)
	}
}

// TestHistogramSnapshotEmpty 验证空 histogram 的快照为零值。
func TestHistogramSnapshotEmpty(t *testing.T) {
	snap := NewHistogram().Snapshot()
	if snap.Count != 0 || snap.P50 != 0 || snap.Max != 0 {
		t.Errorf("空 histogram 快照应为零值，实际 %+v", snap)
	}
}

// TestMergeEncodedAccumulates 验证多次合并是累加而非覆盖。
func TestMergeEncodedAccumulates(t *testing.T) {
	dst := NewHistogram()
	for i := 0; i < 3; i++ {
		src := NewHistogram()
		src.Record(2000)
		encoded, _, err := src.Delta()
		if err != nil {
			t.Fatalf("Delta 失败: %v", err)
		}
		if err := MergeEncoded(dst, encoded); err != nil {
			t.Fatalf("MergeEncoded 失败: %v", err)
		}
	}
	if got := dst.TotalCount(); got != 3 {
		t.Errorf("累计 count = %d, 期望 3", got)
	}
}
