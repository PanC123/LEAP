package scenario

import "fmt"

// buildBaseline 构造基线测试场景：并发固定 1、逐目标串行、循环 N 次。
//
// Baseline 字段非空，由执行器走串行多目标路径。
func buildBaseline(spec Spec) (Plan, error) {
	if len(spec.BaselineTargets) == 0 {
		return Plan{}, fmt.Errorf("%w: 基线场景必须提供至少一个目标", ErrInvalidSpec)
	}
	iterations := spec.BaselineIterations
	if iterations <= 0 {
		iterations = 1
	}
	return Plan{
		Kind: spec.Kind,
		Phases: []PhasePlan{{
			Name:        "baseline",
			Kind:        PhaseSweep,
			Concurrency: 1,
		}},
		Baseline: &BaselinePlan{
			Targets:    spec.BaselineTargets,
			Iterations: iterations,
			FileSize:   spec.FileSize,
		},
	}, nil
}
