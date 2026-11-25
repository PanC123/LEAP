package master

import (
	"testing"

	"github.com/PanC123/LEAP/internal/protocol"
)

// TestRedirectLatencyAggregatedSeparately 验证 redirect_latency 差量进入独立 histogram，
// 不与主 latency 混在一起（主 p99 不受 302 快请求拉低）。
func TestRedirectLatencyAggregatedSeparately(t *testing.T) {
	a := NewAggregator(nil)

	// 主延迟：10 条 100ms 量级记录。
	mainDelta := latencyDelta(t, 10)
	// 重定向延迟：2 条 1ms 量级记录（用同一 helper 构造，count 区分即可）。
	redirDelta := latencyDelta(t, 2)

	a.Ingest(protocol.ReportRequest{
		SlaveID:         "slv_r",
		TaskID:          "tsk_r",
		Latency:         mainDelta,
		RedirectLatency: redirDelta,
	})

	mainSnap := a.GlobalLatency()
	redirSnap := a.GlobalRedirectLatency()

	if mainSnap.Count != 10 {
		t.Errorf("主 histogram count = %d, 期望 10", mainSnap.Count)
	}
	if redirSnap.Count != 2 {
		t.Errorf("redirect histogram count = %d, 期望 2", redirSnap.Count)
	}

	perSlave := a.SlaveRedirectLatency("slv_r")
	if perSlave.Count != 2 {
		t.Errorf("单 slave redirect count = %d, 期望 2", perSlave.Count)
	}
}
