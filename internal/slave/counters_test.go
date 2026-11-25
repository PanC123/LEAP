package slave

import (
	"testing"
	"time"

	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/scenario"
)

// TestCountersDestinationAndRequestLog 验证目标流量累计与可选请求明细。
func TestCountersDestinationAndRequestLog(t *testing.T) {
	c := NewCounters()
	c.SetRecordRequests(true)
	c.RecordDestination("art.example.com", "10.0.0.1", string(scenario.DirectionUpload), 1024, false)
	c.RecordDestination("art.example.com", "10.0.0.1", string(scenario.DirectionDownload), 2048, true)
	c.RecordRequest(protocol.RequestRecord{
		TS: time.Now().UTC(), Direction: "download", Method: "GET", URL: "http://art.example.com/a",
		Host: "art.example.com", IP: "10.0.0.1", Status: 200, DurationMs: 12.5, Bytes: 2048,
	})

	dests := c.Destinations()
	if len(dests) != 1 {
		t.Fatalf("目标数 = %d, 期望 1", len(dests))
	}
	if dests[0].Requests != 2 || dests[0].Failed != 1 || dests[0].TxBytes != 1024 || dests[0].RxBytes != 2048 {
		t.Errorf("目标累计 = %+v", dests[0])
	}
	if got := len(c.Requests()); got != 1 {
		t.Fatalf("请求明细 = %d 条, 期望 1", got)
	}
	c.ClearRequests()
	if got := len(c.Requests()); got != 0 {
		t.Errorf("清空后请求明细 = %d 条, 期望 0", got)
	}
}

// TestCountersRequestLogDisabled 验证未开启时不会积累请求明细。
func TestCountersRequestLogDisabled(t *testing.T) {
	c := NewCounters()
	c.RecordRequest(protocol.RequestRecord{URL: "http://x"})
	if got := len(c.Requests()); got != 0 {
		t.Errorf("未开启时请求明细 = %d 条, 期望 0", got)
	}
}
