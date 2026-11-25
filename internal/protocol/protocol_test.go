package protocol

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// assertJSONFields 断言 v 序列化后的 JSON 对象恰好包含 want 中的全部字段名。
// 字段名漂移（拼写错误、tag 改名）会直接导致本用例失败。
func assertJSONFields(t *testing.T, v any, want []string) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	got := make(map[string]bool, len(obj))
	for k := range obj {
		got[k] = true
	}
	for _, field := range want {
		if !got[field] {
			t.Errorf("JSON 缺少字段 %q，实际字段: %v", field, obj)
		}
		delete(got, field)
	}
	if len(got) > 0 {
		t.Errorf("JSON 出现未预期字段: %v", got)
	}
}

// roundTrip 编码 → 解码 → 比对，验证 DTO 的 JSON 往返无损。
func roundTrip[T any](t *testing.T, in T) T {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("往返结果不一致:\n输入: %+v\n输出: %+v", in, out)
	}
	return out
}

func TestRegisterRequestJSONRoundTrip(t *testing.T) {
	in := RegisterRequest{
		Hostname:      "node-1",
		OS:            "linux",
		Arch:          "amd64",
		CPUCores:      8,
		MemTotalBytes: 1 << 34,
		AgentVersion:  "dev",
		Role:          "worker",
	}
	assertJSONFields(t, in, []string{
		"hostname", "os", "arch", "cpu_cores",
		"mem_total_bytes", "agent_version", "role",
	})
	roundTrip(t, in)
}

func TestRegisterResponseJSONRoundTrip(t *testing.T) {
	in := RegisterResponse{SlaveID: "slv_abc", Token: "deadbeef", State: "pending", Version: Version}
	assertJSONFields(t, in, []string{"slave_id", "token", "state", "version"})
	roundTrip(t, in)
}

func TestRegisterResponseOmitsEmptyToken(t *testing.T) {
	raw, err := json.Marshal(RegisterResponse{SlaveID: "slv_abc", State: "trusted", Version: Version})
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	if _, ok := obj["token"]; ok {
		t.Error("token 为空时应被 omitempty 省略")
	}
}

func TestReportRequestJSONRoundTrip(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	in := ReportRequest{
		SlaveID:   "slv_abc",
		Seq:       42,
		Timestamp: now,
		Role:      "worker",
		TaskID:    "tsk_abc",
		Phase:     "upload",
		CmdAck:    7,
	}
	assertJSONFields(t, in, []string{
		"slave_id", "seq", "timestamp", "role", "task_id",
		"phase", "cmd_ack",
	})
	roundTrip(t, in)
}

func TestReportRequestOmitsEmptyOptionalFields(t *testing.T) {
	raw, err := json.Marshal(ReportRequest{SlaveID: "slv_abc", Seq: 1})
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	for _, field := range []string{"os", "load", "bandwidth", "latency", "local", "files", "task_id", "phase", "error"} {
		if _, ok := obj[field]; ok {
			t.Errorf("可选字段 %q 为空时应被省略", field)
		}
	}
	for _, field := range []string{"slave_id", "seq", "timestamp", "role", "cmd_ack"} {
		if _, ok := obj[field]; !ok {
			t.Errorf("必填字段 %q 不应被省略", field)
		}
	}
}

func TestLatencyDeltaJSONRoundTrip(t *testing.T) {
	in := LatencyDelta{B64: "abc", Count: 100}
	assertJSONFields(t, in, []string{"b64", "count"})
	roundTrip(t, in)
}

func TestLocalStateJSONRoundTrip(t *testing.T) {
	in := LocalState{
		FilesReady:        100,
		FilesPlanned:      100,
		FilesUploaded:     3,
		PoolBytes:         1 << 30,
		DiskTotalBytes:    40 << 30,
		DiskUsedBytes:     13 << 30,
		DiskWatermark:     0.9,
		LocalCap:          42,
		LimitReason:       "disk",
		NICBps:            1024,
		BandwidthLimitBps: 2048,
		BandwidthLocked:   true,
	}
	assertJSONFields(t, in, []string{
		"files_ready", "files_planned", "files_uploaded", "pool_bytes",
		"disk_total_bytes", "disk_used_bytes", "disk_watermark", "local_cap",
		"limit_reason", "nic_bps", "bandwidth_limit_bps", "bandwidth_locked",
	})
	roundTrip(t, in)
}

func TestFileInfoJSONRoundTrip(t *testing.T) {
	in := FileInfo{Index: 1, Name: "1.data", Size: 1024, Uploaded: true}
	assertJSONFields(t, in, []string{"index", "name", "size", "uploaded"})
	roundTrip(t, in)
}

func TestCommandJSONRoundTrip(t *testing.T) {
	in := Command{
		Type:     CommandStart,
		Version:  3,
		TaskID:   "tsk_abc",
		IssuedAt: time.Now().UTC().Truncate(time.Second),
		Target:   100,
		RampSecs: 30,
		Settings: SlaveSettings{BandwidthLimitBps: 1000, DiskWatermark: 0.9, ReportIntervalMs: 1000},
		Scenario: ScenarioSpec{
			Kind:      "generic_upload",
			BaseURL:   "http://127.0.0.1:8082",
			RepoPath:  "bench-local",
			FileSize:  1024,
			FileCount: 10,
		},
	}
	assertJSONFields(t, in, []string{
		"type", "version", "task_id", "issued_at",
		"target_concurrency", "ramp_seconds", "settings", "scenario",
	})
	roundTrip(t, in)
}

func TestSlaveSettingsJSONRoundTrip(t *testing.T) {
	in := SlaveSettings{BandwidthLimitBps: 100, DiskWatermark: 0.8, ReportIntervalMs: 500}
	assertJSONFields(t, in, []string{"bandwidth_limit_bps", "disk_watermark", "report_interval_ms"})
	roundTrip(t, in)
}

func TestScenarioSpecJSONRoundTrip(t *testing.T) {
	in := ScenarioSpec{
		Kind:               "generic_mixed",
		BaseURL:            "http://127.0.0.1:8082",
		RepoPath:           "bench-local",
		Credential:         &CredentialSpec{Kind: "basic", Username: "admin", Secret: "pw"},
		FileSize:           1024,
		FileCount:          10,
		UploadPercent:      30,
		ProbeMethod:        "GET",
		ProbeHeaders:       map[string]string{"X-Test": "1"},
		BaselineTargets:    []BaselineTarget{{Name: "lb", URL: "http://lb", Repo: "r"}},
		BaselineIterations: 3,
	}
	assertJSONFields(t, in, []string{
		"kind", "base_url", "repo_path", "credential", "file_size", "file_count",
		"upload_percent", "probe_method", "probe_headers", "baseline_targets",
		"baseline_iterations",
	})
	roundTrip(t, in)
}

func TestCredentialSpecJSONRoundTrip(t *testing.T) {
	in := CredentialSpec{Kind: "basic", Username: "admin", Secret: "abc"}
	assertJSONFields(t, in, []string{"kind", "username", "secret"})
	roundTrip(t, in)
}

func TestBaselineTargetJSONRoundTrip(t *testing.T) {
	in := BaselineTarget{
		Name: "lb", URL: "http://lb", Repo: "r",
		TargetID: "tgt_1", CredentialID: "cred_1",
		Credential: &CredentialSpec{Kind: "basic", Username: "u", Secret: "s"},
	}
	assertJSONFields(t, in, []string{"name", "url", "repo", "target_id", "credential_id", "credential"})
	roundTrip(t, in)
}

func TestPollRequestJSONRoundTrip(t *testing.T) {
	in := PollRequest{LastVersion: 9, WaitSecs: 25}
	assertJSONFields(t, in, []string{"last_version", "wait_secs"})
	roundTrip(t, in)
}

func TestPollResponseJSONRoundTrip(t *testing.T) {
	in := PollResponse{State: "trusted", WaitSecs: 25}
	assertJSONFields(t, in, []string{"state", "wait_secs"})
	roundTrip(t, in)
}

func TestStopAckRequestJSONRoundTrip(t *testing.T) {
	in := StopAckRequest{
		Version: 5,
		TaskID:  "tsk_abc",
		Final:   &ReportRequest{SlaveID: "slv_abc", Seq: 100},
		Aborted: false,
	}
	assertJSONFields(t, in, []string{"version", "task_id", "final", "aborted"})
	roundTrip(t, in)
}

func TestStopAckResponseJSONRoundTrip(t *testing.T) {
	in := StopAckResponse{Accepted: true}
	assertJSONFields(t, in, []string{"accepted"})
	roundTrip(t, in)
}

func TestStatusForCode(t *testing.T) {
	cases := []struct {
		code string
		want int
	}{
		{ErrInvalidToken, 401},
		{ErrUnknownSlave, 404},
		{ErrRevoked, 403},
		{ErrNotTrusted, 403},
		{ErrBadRequest, 400},
		{ErrInternal, 500},
		{"unknown_code", 500},
	}
	for _, c := range cases {
		if got := StatusForCode(c.code); got != c.want {
			t.Errorf("StatusForCode(%q) = %d, 期望 %d", c.code, got, c.want)
		}
	}
}

func TestWriteAndReadJSON(t *testing.T) {
	var buf bytes.Buffer
	in := RegisterRequest{Hostname: "h"}
	if err := WriteJSON(&buf, in); err != nil {
		t.Fatalf("WriteJSON 失败: %v", err)
	}
	var out RegisterRequest
	if err := ReadJSON(&buf, &out); err != nil {
		t.Fatalf("ReadJSON 失败: %v", err)
	}
	if out != in {
		t.Errorf("往返结果不一致: %+v != %+v", out, in)
	}
}
