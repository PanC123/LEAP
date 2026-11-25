package slave

import (
	"testing"
	"time"
)

// 本文件是主理人的**独立**验收测试，不复用工程师的实现测试代码。
// 目的：交叉验证。若实现与测试共享同一个理解错误，独立实现能发现。

// rampFixture 构造一个可控的 RampController，绕过时间依赖。
func rampFixture(running int) *RampController {
	c := NewRampController()
	c.running = running
	return c
}

// tickAt 在指定时刻推进一帧。
func tickAt(c *RampController, base time.Time, sec int) int {
	return c.Tick(base.Add(time.Duration(sec)*time.Second), 1<<30)
}

// tickWithExec 模拟真实执行器：Tick 得到期望值后回写 running（槽位数）。
// 真实运行时由 executor.reconcile 调用 SetRunning(len(e.slots))。
func tickWithExec(c *RampController, base time.Time, sec int, allowed int) int {
	got := c.Tick(base.Add(time.Duration(sec)*time.Second), allowed)
	c.SetRunning(got)
	return got
}

// C2 (R2) 稳定后调高：起点必须是当前实际并发，不是 0。
func TestIndependent_R2_StableRaiseStartsFromCurrent(t *testing.T) {
	base := time.Now()
	c := rampFixture(100)
	c.SetTarget(200, 30, base)

	if got := c.Tick(base, 1<<30); got != 100 {
		t.Fatalf("t=0 应为 100（当前实际并发），实际 %d", got)
	}
	// 100→200 走 30s，t=15s 恰在中点 → 150
	if got := tickAt(c, base, 15); got < 149 || got > 151 {
		t.Fatalf("t=15s 应约 150（中点），实际 %d", got)
	}
	if got := tickAt(c, base, 30); got != 200 {
		t.Fatalf("t=30s 应为 200，实际 %d", got)
	}
}

// C3 (R3) 各 slave 起点不同：总并发必须连续无凹陷。
// 这是共识 §2.2.1 的核心语义：master 不能下发统一起点。
func TestIndependent_R3_TotalConcurrencyHasNoDip(t *testing.T) {
	base := time.Now()
	s1 := rampFixture(100)
	s2 := rampFixture(40)
	s1.SetTarget(200, 30, base)
	s2.SetTarget(200, 30, base)

	prevTotal := -1
	for sec := 0; sec <= 30; sec++ {
		a := s1.Tick(base.Add(time.Duration(sec)*time.Second), 1<<30)
		b := s2.Tick(base.Add(time.Duration(sec)*time.Second), 1<<30)
		total := a + b

		if prevTotal >= 0 && total < prevTotal {
			t.Fatalf("t=%ds 总并发下降：%d → %d（出现凹陷）", sec, prevTotal, total)
		}
		if prevTotal >= 0 && total-prevTotal > 20 {
			t.Fatalf("t=%ds 总并发突增：%d → %d（单步跳变过大）", sec, prevTotal, total)
		}
		if total < 140 {
			t.Fatalf("t=%ds 总并发 %d < 140（起点之和），说明起点用错", sec, total)
		}
		prevTotal = total
	}
	// 两个 slave 各自爬到 200，总和 400
	if prevTotal != 400 {
		t.Fatalf("t=30s 总并发应为 400（两个 slave 各 200），实际 %d", prevTotal)
	}
}

// C4 (R4) 过渡中再调整：新起点必须是当前瞬时值。
func TestIndependent_R4_RetargetUsesInstantValue(t *testing.T) {
	base := time.Now()
	c := rampFixture(100)
	c.SetTarget(200, 30, base)

	// 推进 10s（模拟执行器回写 running），期望值应为 100 + (200-100)*10/30 ≈ 133
	got := 0
	for sec := 0; sec <= 10; sec++ {
		got = tickWithExec(c, base, sec, 1<<30)
	}
	if got < 132 || got > 134 {
		t.Fatalf("t=10s 应约 133，实际 %d", got)
	}
	const instant = 133

	// 过渡中改目标为 300，新起点应是当前瞬时值 133
	c.SetTarget(300, 30, base.Add(10*time.Second))
	next := c.Tick(base.Add(10*time.Second), 1<<30)
	if next < instant-1 || next > instant+1 {
		t.Fatalf("重设目标后第一个 tick 应约 %d（当前瞬时值），实际 %d", instant, next)
	}
	if next == 100 {
		t.Fatalf("重设目标后起点不能用上一轮 rampFrom(100)")
	}
	if next >= 200 {
		t.Fatalf("重设目标后起点不能用 rampTo(200)，实际 %d", next)
	}
}

// C5 (R5) 约束阻塞：期望值恒定，且过渡时钟不推进。
func TestIndependent_R5_ConstraintBlocksAndFreezesClock(t *testing.T) {
	base := time.Now()
	c := rampFixture(100)
	c.SetTarget(200, 30, base)

	// allowed=100 阻塞增长：t=0..20 全部受限，过渡时钟冻结
	for sec := 0; sec <= 20; sec++ {
		got := c.Tick(base.Add(time.Duration(sec)*time.Second), 100)
		if got != 100 {
			t.Fatalf("t=%ds 受限时期望值应为 100，实际 %d", sec, got)
		}
	}
	if el := c.Elapsed(); el != 0 {
		t.Fatalf("约束阻塞期间 rampElapsed 不应推进，实际 %v", el)
	}

	// t=21s 解除约束：从冻结点继续爬升，此时仅推进 1s → 100 + 100*1/30 ≈ 103
	got := c.Tick(base.Add(21*time.Second), 1<<30)
	if got < 102 || got > 105 {
		t.Fatalf("解除约束后 t=21s 应约 103，实际 %d", got)
	}
	// t=50s：累计推进 30s，应到 200
	got = c.Tick(base.Add(50*time.Second), 1<<30)
	if got != 200 {
		t.Fatalf("t=50s 应已到 200，实际 %d", got)
	}
}

// C6 (R6) 约束解除后无跳变：解除瞬间的增量应与正常推进同量级。
func TestIndependent_R6_NoJumpAfterConstraintRelease(t *testing.T) {
	base := time.Now()
	c := rampFixture(100)
	c.SetTarget(200, 30, base)

	// 阻塞 20s
	for sec := 0; sec <= 20; sec++ {
		c.Tick(base.Add(time.Duration(sec)*time.Second), 100)
	}
	before := c.running
	_ = before

	// 解除后第一帧
	got := c.Tick(base.Add(21*time.Second), 1<<30)
	if got < 100 || got > 115 {
		t.Fatalf("解除约束后不应跳变，实际 %d（应仍在 100 附近缓慢上升）", got)
	}
}

// C7 (R7) 收缩不被约束阻挡：allowed 小于目标时仍应平滑下降。
func TestIndependent_R7_ContractionNotBlockedByConstraint(t *testing.T) {
	base := time.Now()
	c := rampFixture(200)
	c.SetTarget(100, 30, base)

	got := c.Tick(base, 1<<30)
	if got != 200 {
		t.Fatalf("t=0 应为 200（当前值），实际 %d", got)
	}
	// allowed=100 远小于收缩目标，不应把收缩过程瞬间拉到底
	got = c.Tick(base.Add(15*time.Second), 100)
	if got < 140 || got > 160 {
		t.Fatalf("收缩中期应约 150（平滑），实际 %d —— 被约束瞬间拉到底了", got)
	}
}

// C8 (R8) 停止冻结。
func TestIndependent_R8_FreezeStopsGrowth(t *testing.T) {
	base := time.Now()
	c := rampFixture(150)
	c.SetTarget(200, 30, base)
	c.Tick(base.Add(10*time.Second), 1<<30)

	c.Freeze(base.Add(10 * time.Second))
	for sec := 10; sec <= 40; sec++ {
		got := c.Tick(base.Add(time.Duration(sec)*time.Second), 1<<30)
		if got != 150 {
			t.Fatalf("冻结后 t=%ds 应恒为 150，实际 %d", sec, got)
		}
	}
}

// C9 (R9) 零过渡时长：立即生效。
func TestIndependent_R9_ZeroRampAppliesImmediately(t *testing.T) {
	base := time.Now()
	c := rampFixture(100)
	c.SetTarget(50, 0, base)
	if got := c.Tick(base, 1<<30); got != 50 {
		t.Fatalf("ramp=0 应立即为 50，实际 %d", got)
	}
}

// C10 (R10) 取整：round(0.5)=1。
func TestIndependent_R10_Rounding(t *testing.T) {
	base := time.Now()
	c := rampFixture(0)
	c.SetTarget(1, 10, base)

	got := c.Tick(base.Add(5*time.Second), 1<<30)
	if got != 1 {
		t.Fatalf("t=5s 应为 1（round(0.5)=1），实际 %d", got)
	}
	if got := c.Tick(base.Add(10*time.Second), 1<<30); got != 1 {
		t.Fatalf("t=10s 应为 1，实际 %d", got)
	}
}

// C-EXTRA 过渡途中再设目标，累计总爬升不应倒退（单调性）。
func TestIndependent_MonotonicGrowthBetweenRetargets(t *testing.T) {
	base := time.Now()
	c := rampFixture(0)
	c.SetTarget(100, 20, base)

	last := 0
	for sec := 1; sec <= 20; sec++ {
		got := c.Tick(base.Add(time.Duration(sec)*time.Second), 1<<30)
		if got < last {
			t.Fatalf("t=%ds 期望值倒退：%d → %d", sec, last, got)
		}
		last = got
	}
	if last != 100 {
		t.Fatalf("t=20s 应达 100，实际 %d", last)
	}
}
