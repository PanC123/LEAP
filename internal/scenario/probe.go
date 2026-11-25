package scenario

import (
	"fmt"
)

// buildProbe 构造 HTTP 拨测场景。
//
// 拨测目标就是 Spec.BaseURL（整条 URL），不需要文件；
// 槽位数量取 FileCount（master 侧把目标并发写进 FileCount）。
func buildProbe(spec Spec) (Plan, error) {
	if spec.BaseURL == "" {
		return Plan{}, fmt.Errorf("%w: 拨测场景必须提供 base_url", ErrInvalidSpec)
	}
	count := spec.FileCount
	if count <= 0 {
		count = 1
	}
	headers := mergeHeaders(AuthHeaders(spec.Credential), spec.ProbeHeaders)
	method := methodOrDefault(spec.ProbeMethod)
	// 请求体类型决定 Content-Type（除非用户已显式指定）。
	if spec.ProbeBody != "" && spec.ProbeBodyType != "" {
		if _, ok := headers["Content-Type"]; !ok {
			headers["Content-Type"] = contentTypeFor(spec.ProbeBodyType)
		}
	}

	slots := make([]SlotPlan, 0, count)
	for i := 0; i < count; i++ {
		slots = append(slots, SlotPlan{
			Index:     i,
			Direction: DirectionDownload,
			FileIndex: -1, // 拨测没有文件
			Request: Request{
				Method:   method,
				URL:      spec.BaseURL,
				Header:   headers,
				Body:     spec.ProbeBody,
				BodyType: spec.ProbeBodyType,
			},
		})
	}

	return Plan{
		Kind: spec.Kind,
		Phases: []PhasePlan{{
			Name:        "probe",
			Kind:        PhaseContinuous,
			Concurrency: count,
			Slots:       slots,
		}},
	}, nil
}
