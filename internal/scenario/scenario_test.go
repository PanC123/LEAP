package scenario

import (
	"strings"
	"testing"
)

// genericSpec 构造一个通用的 Generic 场景参数。
func genericSpec(kind Kind, fileCount int, uploadPercent int) Spec {
	return Spec{
		Kind:          kind,
		BaseURL:       "http://127.0.0.1:8082",
		RepoPath:      "bench-local",
		Credential:    &Credential{Kind: "basic", Username: "admin", Secret: "pw"},
		FileSize:      1024,
		FileCount:     fileCount,
		UploadPercent: uploadPercent,
	}
}

// TestGenericUploadPlan 验证：1 个 PhaseContinuous，槽位数 == FileCount，
// 每个槽位 FileIndex 唯一。
func TestGenericUploadPlan(t *testing.T) {
	plan, err := Build(genericSpec(KindGenericUpload, 5, 0))
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	if len(plan.Phases) != 1 {
		t.Fatalf("阶段数 = %d, 期望 1", len(plan.Phases))
	}
	phase := plan.Phases[0]
	if phase.Kind != PhaseContinuous {
		t.Errorf("阶段类型 = %q, 期望 %q", phase.Kind, PhaseContinuous)
	}
	if len(phase.Slots) != 5 {
		t.Fatalf("槽位数 = %d, 期望 5", len(phase.Slots))
	}
	if phase.Concurrency != 5 {
		t.Errorf("阶段并发 = %d, 期望 5", phase.Concurrency)
	}
	seen := map[int]bool{}
	for _, slot := range phase.Slots {
		if slot.Direction != DirectionUpload {
			t.Errorf("槽位 %d 方向 = %q, 期望上传", slot.Index, slot.Direction)
		}
		if seen[slot.FileIndex] {
			t.Errorf("FileIndex %d 重复", slot.FileIndex)
		}
		seen[slot.FileIndex] = true
	}
	for i := 0; i < 5; i++ {
		if !seen[i] {
			t.Errorf("缺少文件 %d 的槽位", i)
		}
	}
}

// TestGenericDownloadPlan 验证：种子上传 + 连续下载两段，下载槽位与文件一一对应。
func TestGenericDownloadPlan(t *testing.T) {
	plan, err := Build(genericSpec(KindGenericDownload, 4, 0))
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	if len(plan.Phases) != 2 {
		t.Fatalf("阶段数 = %d, 期望 2", len(plan.Phases))
	}
	seed := plan.Phases[0]
	if seed.Kind != PhaseSweep {
		t.Errorf("第一阶段类型 = %q, 期望 %q", seed.Kind, PhaseSweep)
	}
	if len(seed.Seed) != 4 {
		t.Errorf("种子上传槽位数 = %d, 期望 4", len(seed.Seed))
	}
	for _, slot := range seed.Seed {
		if slot.Direction != DirectionUpload {
			t.Errorf("种子槽位方向 = %q, 期望上传", slot.Direction)
		}
	}
	dl := plan.Phases[1]
	if dl.Kind != PhaseContinuous {
		t.Errorf("第二阶段类型 = %q, 期望 %q", dl.Kind, PhaseContinuous)
	}
	if len(dl.Slots) != 4 {
		t.Fatalf("下载槽位数 = %d, 期望 4", len(dl.Slots))
	}
	seen := map[int]bool{}
	for _, slot := range dl.Slots {
		if slot.Direction != DirectionDownload {
			t.Errorf("下载槽位方向 = %q, 期望下载", slot.Direction)
		}
		if seen[slot.FileIndex] {
			t.Errorf("下载槽位 FileIndex %d 重复", slot.FileIndex)
		}
		seen[slot.FileIndex] = true
	}
}

// TestGenericMixedPoolPartition 验证混合场景的池划分：上传池 = round(并发×30%)，
// 上传池用文件 [0,n)，下载池用文件 [n, 并发)，两池不重叠。
func TestGenericMixedPoolPartition(t *testing.T) {
	const conc = 10
	plan, err := Build(genericSpec(KindGenericMixed, conc, 30))
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	if len(plan.Phases) != 2 {
		t.Fatalf("阶段数 = %d, 期望 2（种子上传 + 连续阶段）", len(plan.Phases))
	}
	mixed := plan.Phases[1]
	if len(mixed.Slots) != conc {
		t.Fatalf("混合阶段槽位数 = %d, 期望 %d", len(mixed.Slots), conc)
	}

	wantUpload := 3 // round(10 * 0.3) = 3
	uploadFiles := map[int]bool{}
	downloadFiles := map[int]bool{}
	uploadSlots, downloadSlots := 0, 0
	for _, slot := range mixed.Slots {
		switch slot.Direction {
		case DirectionUpload:
			uploadSlots++
			uploadFiles[slot.FileIndex] = true
		case DirectionDownload:
			downloadSlots++
			downloadFiles[slot.FileIndex] = true
		}
	}
	if uploadSlots != wantUpload {
		t.Errorf("上传池槽位数 = %d, 期望 %d", uploadSlots, wantUpload)
	}
	if downloadSlots != conc-wantUpload {
		t.Errorf("下载池槽位数 = %d, 期望 %d", downloadSlots, conc-wantUpload)
	}
	for i := 0; i < wantUpload; i++ {
		if !uploadFiles[i] {
			t.Errorf("上传池缺少文件 %d", i)
		}
	}
	for i := wantUpload; i < conc; i++ {
		if !downloadFiles[i] {
			t.Errorf("下载池缺少文件 %d", i)
		}
	}
	for i := range uploadFiles {
		if downloadFiles[i] {
			t.Errorf("文件 %d 同时出现在上传池与下载池", i)
		}
	}
}

// TestMixedUploadPercentZero 验证 UploadPercent=0 时全部为下载池。
func TestMixedUploadPercentZero(t *testing.T) {
	plan, err := Build(genericSpec(KindGenericMixed, 4, 0))
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	mixed := plan.Phases[1]
	for _, slot := range mixed.Slots {
		if slot.Direction != DirectionDownload {
			t.Errorf("UploadPercent=0 时不应有上传槽位，实际方向 %q", slot.Direction)
		}
	}
}

// TestMixedUploadPercentHundred 验证 UploadPercent=100 时全部为上传池。
func TestMixedUploadPercentHundred(t *testing.T) {
	plan, err := Build(genericSpec(KindGenericMixed, 4, 100))
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	mixed := plan.Phases[1]
	for _, slot := range mixed.Slots {
		if slot.Direction != DirectionUpload {
			t.Errorf("UploadPercent=100 时不应有下载槽位，实际方向 %q", slot.Direction)
		}
	}
}

// TestHTTPProbePlan 验证拨测场景 FileIndex == -1。
func TestHTTPProbePlan(t *testing.T) {
	spec := Spec{
		Kind:         KindHTTPProbe,
		BaseURL:      "http://example.com/health",
		FileCount:    3,
		ProbeMethod:  "GET",
		ProbeHeaders: map[string]string{"X-Test": "1"},
		Credential:   &Credential{Kind: "token", Secret: "abc"},
	}
	plan, err := Build(spec)
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	if len(plan.Phases) != 1 {
		t.Fatalf("阶段数 = %d, 期望 1", len(plan.Phases))
	}
	for _, slot := range plan.Phases[0].Slots {
		if slot.FileIndex != -1 {
			t.Errorf("拨测槽位 FileIndex = %d, 期望 -1", slot.FileIndex)
		}
		if slot.Request.URL != spec.BaseURL {
			t.Errorf("拨测 URL = %q, 期望 %q", slot.Request.URL, spec.BaseURL)
		}
		if slot.Request.Header["Authorization"] != "Bearer abc" {
			t.Errorf("拨测 Authorization = %q", slot.Request.Header["Authorization"])
		}
		if slot.Request.Header["X-Test"] != "1" {
			t.Errorf("拨测自定义请求头丢失")
		}
	}
}

// TestBaselinePlan 验证基线场景：Baseline != nil 且目标数 == 输入数。
func TestBaselinePlan(t *testing.T) {
	targets := []BaselineTarget{
		{Name: "lb", URL: "http://lb/artifactory/r", Repo: "r"},
		{Name: "node1", URL: "http://n1/artifactory/r", Repo: "r"},
	}
	spec := Spec{
		Kind:               KindBaseline,
		BaseURL:            "http://127.0.0.1:8082",
		BaselineTargets:    targets,
		BaselineIterations: 5,
		FileSize:           1024,
	}
	plan, err := Build(spec)
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	if plan.Baseline == nil {
		t.Fatal("Baseline 不应为 nil")
	}
	if len(plan.Baseline.Targets) != len(targets) {
		t.Errorf("目标数 = %d, 期望 %d", len(plan.Baseline.Targets), len(targets))
	}
	if plan.Baseline.Iterations != 5 {
		t.Errorf("迭代次数 = %d, 期望 5", plan.Baseline.Iterations)
	}
	if plan.Baseline.FileSize != 1024 {
		t.Errorf("文件大小 = %d, 期望 1024", plan.Baseline.FileSize)
	}
}

// TestBuildUnknownKind 验证未知场景类型返回错误。
func TestBuildUnknownKind(t *testing.T) {
	if _, err := Build(Spec{Kind: "nope"}); err == nil {
		t.Fatal("未知场景类型应返回错误")
	}
}

// TestBuildInvalidSpec 验证非法参数返回错误。
func TestBuildInvalidSpec(t *testing.T) {
	cases := []Spec{
		{Kind: KindGenericUpload, BaseURL: "http://x", FileSize: 1024, FileCount: 0},
		{Kind: KindGenericUpload, BaseURL: "http://x", FileSize: 0, FileCount: 1},
		{Kind: KindGenericUpload, BaseURL: "", FileSize: 1024, FileCount: 1},
		{Kind: KindGenericMixed, BaseURL: "http://x", FileSize: 1024, FileCount: 1, UploadPercent: 150},
		{Kind: KindBaseline, BaseURL: "http://x"},
		{Kind: KindHTTPProbe},
	}
	for i, spec := range cases {
		if _, err := Build(spec); err == nil {
			t.Errorf("用例 %d: 非法参数应返回错误", i)
		}
	}
}

// TestFileURLTemplate 验证文件 URL 模板结构与占位符替换。
func TestFileURLTemplate(t *testing.T) {
	tmpl := FileURL("http://127.0.0.1:8082", "bench-local")
	if !strings.Contains(tmpl, "bench/{task_id}/{slave_id}/{index}.data") {
		t.Errorf("文件 URL 模板 = %q, 期望包含 bench/{task_id}/{slave_id}/{index}.data", tmpl)
	}
	got := RenderURL(tmpl, "tsk_1", "slv_2", 7)
	want := "http://127.0.0.1:8082/bench-local/bench/tsk_1/slv_2/7.data"
	if got != want {
		t.Errorf("RenderURL = %q, 期望 %q", got, want)
	}
}

// TestAuthHeaders 验证三种凭据的请求头。
func TestAuthHeaders(t *testing.T) {
	basic := AuthHeaders(&Credential{Kind: "basic", Username: "admin", Secret: "pw"})
	if basic["Authorization"] != "Basic YWRtaW46cHc=" {
		t.Errorf("Basic Authorization = %q", basic["Authorization"])
	}
	apiKey := AuthHeaders(&Credential{Kind: "apikey", Secret: "key"})
	if apiKey["X-JFrog-Art-Api"] != "key" {
		t.Errorf("API Key 请求头 = %v", apiKey)
	}
	token := AuthHeaders(&Credential{Kind: "token", Secret: "tok"})
	if token["Authorization"] != "Bearer tok" {
		t.Errorf("Token Authorization = %q", token["Authorization"])
	}
	if len(AuthHeaders(nil)) != 0 {
		t.Error("无凭据时不应有请求头")
	}
}

// TestGenericUploadCarriesUniquePath 验证独立文件名开关被带入执行计划。
func TestGenericUploadCarriesUniquePath(t *testing.T) {
	spec := genericSpec(KindGenericUpload, 2, 0)
	spec.UniqueUpload = true
	spec.UniqueUploadPath = true
	plan, err := Build(spec)
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	if !plan.UniqueUpload || !plan.UniqueUploadPath {
		t.Fatalf("plan UniqueUpload=%v UniqueUploadPath=%v, 期望都为 true", plan.UniqueUpload, plan.UniqueUploadPath)
	}
}
