package master

import (
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/metrics"
	"github.com/PanC123/LEAP/internal/protocol"
)

// TestAggregatorBandwidthIsBitPerSecond 验证 master 聚合速率与 slave 上报口径一致：
// Load.BytesUploaded 是累计字节数，差分后必须 ×8 转成 bit/s。
//
// 旧实现直接返回 bytes/s，SSE 里的 upload_bps 比实时图表（slave 的 bit/s）
// 小 8 倍，导致「当前累计」与压测带宽图相差一个数量级。
func TestAggregatorBandwidthIsBitPerSecond(t *testing.T) {
	a := NewAggregator(nil)
	t0 := time.Now().UTC()

	a.Ingest(protocol.ReportRequest{
		SlaveID: "slv_a", TaskID: "tsk_bw", Timestamp: t0,
		Load: &metrics.LoadMetrics{BytesUploaded: 1000, BytesDownloaded: 2000},
	})
	a.Ingest(protocol.ReportRequest{
		SlaveID: "slv_a", TaskID: "tsk_bw", Timestamp: t0.Add(time.Second),
		Load: &metrics.LoadMetrics{BytesUploaded: 2000, BytesDownloaded: 3000},
	})

	snap := a.Snapshot("tsk_bw")
	if snap.UploadBps != 8000 {
		t.Errorf("upload_bps = %v, 期望 8000（1000 bytes/s × 8）", snap.UploadBps)
	}
	if snap.DownloadBps != 8000 {
		t.Errorf("download_bps = %v, 期望 8000（1000 bytes/s × 8）", snap.DownloadBps)
	}

	// 采样点落库口径也必须与 SSE 一致，否则历史报告又会差 8 倍。
	points := a.Series("tsk_bw", "slv_a", time.Time{})
	if len(points) != 2 {
		t.Fatalf("采样点数 = %d, 期望 2", len(points))
	}
	if points[1].UploadBps != 8000 || points[1].DownloadBps != 8000 {
		t.Errorf("采样点带宽 = (%v, %v), 期望 (8000, 8000)", points[1].UploadBps, points[1].DownloadBps)
	}
}
