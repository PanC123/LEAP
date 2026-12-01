package scenario

import (
	"encoding/base64"
	"fmt"
	"net/http"
)

// validateGeneric 校验 Generic 场景的公共参数。
func validateGeneric(spec Spec) error {
	if spec.FileCount <= 0 {
		return fmt.Errorf("%w: file_count 必须大于 0", ErrInvalidSpec)
	}
	if spec.FileSize <= 0 {
		return fmt.Errorf("%w: file_size 必须大于 0", ErrInvalidSpec)
	}
	if spec.BaseURL == "" {
		return fmt.Errorf("%w: base_url 不能为空", ErrInvalidSpec)
	}
	return nil
}

// buildGenericUpload 构造纯上传场景：1 个 PhaseContinuous，槽位与文件一一对应。
func buildGenericUpload(spec Spec) (Plan, error) {
	if err := validateGeneric(spec); err != nil {
		return Plan{}, err
	}
	return Plan{
		Kind:             spec.Kind,
		UniqueUpload:     spec.UniqueUpload,
		UniqueUploadPath: spec.UniqueUploadPath,
		Phases: []PhasePlan{{
			Name:        "upload",
			Kind:        PhaseContinuous,
			Concurrency: spec.FileCount,
			Slots:       uploadSlots(spec, 0, spec.FileCount),
		}},
	}, nil
}

// buildGenericDownload 构造纯下载场景：先做一次种子上传，再进入下载阶段。
func buildGenericDownload(spec Spec) (Plan, error) {
	if err := validateGeneric(spec); err != nil {
		return Plan{}, err
	}
	return Plan{
		Kind:             spec.Kind,
		UniqueUpload:     spec.UniqueUpload,
		UniqueUploadPath: spec.UniqueUploadPath,
		Phases: []PhasePlan{
			{
				Name:        "seed",
				Kind:        PhaseSweep,
				Concurrency: spec.FileCount,
				Seed:        uploadSlots(spec, 0, spec.FileCount),
			},
			{
				Name:        "download",
				Kind:        PhaseContinuous,
				Concurrency: spec.FileCount,
				Slots:       downloadSlots(spec, 0, spec.FileCount),
			},
		},
	}, nil
}

// buildGenericMixed 构造混合场景：先做一次种子上传，再进入「上传池 + 下载池」并发阶段。
//
// 池划分是**确定性规则**（避免实现时随手取模）：
//   - 上传池槽位数 = round(Concurrency × UploadPercent/100)
//   - 下载池槽位数 = 其余
//   - 上传池用文件 [0, uploadN)，下载池用文件 [uploadN, Concurrency)
func buildGenericMixed(spec Spec) (Plan, error) {
	if err := validateGeneric(spec); err != nil {
		return Plan{}, err
	}
	if spec.UploadPercent < 0 || spec.UploadPercent > 100 {
		return Plan{}, fmt.Errorf("%w: upload_percent 必须在 [0,100]", ErrInvalidSpec)
	}
	uploadN := uploadPoolSize(spec.FileCount, spec.UploadPercent)
	downloadN := spec.FileCount - uploadN

	slots := make([]SlotPlan, 0, spec.FileCount)
	slots = append(slots, uploadSlots(spec, 0, uploadN)...)
	slots = append(slots, downloadSlots(spec, uploadN, downloadN)...)
	for i := range slots {
		slots[i].Index = i
	}

	return Plan{
		Kind:             spec.Kind,
		UniqueUpload:     spec.UniqueUpload,
		UniqueUploadPath: spec.UniqueUploadPath,
		Phases: []PhasePlan{
			{
				Name:        "seed",
				Kind:        PhaseSweep,
				Concurrency: spec.FileCount,
				Seed:        uploadSlots(spec, 0, spec.FileCount),
			},
			{
				Name:        "mixed",
				Kind:        PhaseContinuous,
				Concurrency: spec.FileCount,
				Slots:       slots,
			},
		},
	}, nil
}

// uploadPoolSize 计算混合场景的上传池槽位数：round(并发 × 百分比/100)。
func uploadPoolSize(concurrency, uploadPercent int) int {
	if concurrency <= 0 || uploadPercent <= 0 {
		return 0
	}
	n := (concurrency*uploadPercent + 50) / 100
	if n > concurrency {
		n = concurrency
	}
	return n
}

// uploadSlots 构造 [from, from+count) 区间的上传槽位。
func uploadSlots(spec Spec, from, count int) []SlotPlan {
	slots := make([]SlotPlan, 0, count)
	for i := 0; i < count; i++ {
		fileIdx := from + i
		slots = append(slots, SlotPlan{
			Index:     fileIdx,
			Direction: DirectionUpload,
			FileIndex: fileIdx,
			Request: Request{
				Method:     http.MethodPut,
				URL:        FileURL(spec.BaseURL, spec.RepoPath),
				Header:     AuthHeaders(spec.Credential),
				UploadSize: spec.FileSize,
			},
		})
	}
	return slots
}

// downloadSlots 构造 [from, from+count) 区间的下载槽位。
func downloadSlots(spec Spec, from, count int) []SlotPlan {
	slots := make([]SlotPlan, 0, count)
	for i := 0; i < count; i++ {
		fileIdx := from + i
		slots = append(slots, SlotPlan{
			Index:     fileIdx,
			Direction: DirectionDownload,
			FileIndex: fileIdx,
			Request: Request{
				Method: http.MethodGet,
				URL:    FileURL(spec.BaseURL, spec.RepoPath),
				Header: AuthHeaders(spec.Credential),
			},
		})
	}
	return slots
}

// basicToken 生成 Basic 认证的 base64 载荷。
func basicToken(username, secret string) string {
	return base64.StdEncoding.EncodeToString([]byte(username + ":" + secret))
}
