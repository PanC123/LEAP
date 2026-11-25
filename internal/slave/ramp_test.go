package slave

import (
	"math"
	"testing"
	"time"
)

// unlimited 是「不受本地约束限制」的等价值。
const unlimited = math.MaxInt

// TestRampR1FromZeroToHundred 验证：从 0 爬到 100，t=0 → 0、t=15s → 50、t=30s → 100。
func TestRampR1FromZeroToHundred(t *testing.T) {
	c := NewRampController()
	base := time.Now()
	c.SetTarget(100, 30, base)

	if got := c.Tick(base, unlimited); got != 0 {
		t.Errorf("t=0 期望 0，实际 %d", got)
	}
	if got := c.Tick(base.Add(15*time.Second), unlimited); got != 50 {
		t.Errorf("t=15s 期望 50，实际 %d", got)
	}
	if got := c.Tick(base.Add(30*time.Second), unlimited); got != 100 {
		t.Errorf("t=30s 期望 100，实际 %d", got)
	}
}

// TestRampR2RaiseAfterStable 验证：稳定后调高，过渡起点是 100（不是 0）。
func TestRampR2RaiseAfterStable(t *testing.T) {
	c := NewRampController()
	c.SetRunning(100)
	base := time.Now()
	c.SetTarget(200, 30, base)

	if got := c.Tick(base, unlimited); got != 100 {
		t.Errorf("起点期望 100，实际 %d", got)
	}
	if got := c.Tick(base.Add(30*time.Second), unlimited); got != 200 {
		t.Errorf("t=30s 期望 200，实际 %d", got)
	}
}

// TestRampR3DifferentStartPoints 验证：各 slave 起点不同时，总并发 140 → 200 连续无凹陷。
//
// 全局目标 200 按权重 2:1 拆成配额 134 / 66；slave1 从 100 爬、slave2 从 40 爬。
func TestRampR3DifferentStartPoints(t *testing.T) {
	s1 := NewRampController()
	s1.SetRunning(100)
	s2 := NewRampController()
	s2.SetRunning(40)

	base := time.Now()
	s1.SetTarget(134, 30, base)
	s2.SetTarget(66, 30, base)

	if got := s1.Tick(base, unlimited) + s2.Tick(base, unlimited); got != 140 {
		t.Errorf("起点总并发期望 140，实际 %d", got)
	}

	prev := 140
	for i := 1; i <= 30; i++ {
		at := base.Add(time.Duration(i) * time.Second)
		total := s1.Tick(at, unlimited) + s2.Tick(at, unlimited)
		if total < prev {
			t.Fatalf("t=%ds 总并发出现凹陷：%d < %d", i, total, prev)
		}
		prev = total
	}
	if prev != 200 {
		t.Errorf("终点总并发期望 200，实际 %d", prev)
	}
}

// TestRampR4AdjustDuringTransition 验证：过渡中再调整，新起点是当前瞬时值 150。
func TestRampR4AdjustDuringTransition(t *testing.T) {
	c := NewRampController()
	c.SetRunning(100)
	base := time.Now()
	c.SetTarget(200, 30, base)

	// 过渡进行到第 10 秒，执行器回写的实际并发是 150。
	if got := c.Tick(base.Add(10*time.Second), unlimited); got != 133 {
		t.Errorf("t=10s 期望 133，实际 %d", got)
	}
	c.SetRunning(150)

	c.SetTarget(300, 30, base.Add(10*time.Second))
	if got := c.Tick(base.Add(10*time.Second), unlimited); got != 150 {
		t.Errorf("新起点期望 150，实际 %d", got)
	}
	if got := c.Tick(base.Add(40*time.Second), unlimited); got != 300 {
		t.Errorf("t=40s 期望 300，实际 %d", got)
	}
}

// TestRampR5ConstraintBlocks 验证：约束阻塞时期望值恒为 100，且过渡时钟不推进。
func TestRampR5ConstraintBlocks(t *testing.T) {
	c := NewRampController()
	c.SetRunning(100)
	base := time.Now()
	c.SetTarget(200, 30, base)

	for i := 0; i <= 3; i++ {
		at := base.Add(time.Duration(i) * 10 * time.Second)
		if got := c.Tick(at, 100); got != 100 {
			t.Fatalf("t=%ds 期望 100，实际 %d", i*10, got)
		}
		if got := c.Elapsed(); got != 0 {
			t.Fatalf("t=%ds 过渡时钟被推进：%v", i*10, got)
		}
	}
}

// TestRampR6ConstraintReleased 验证：约束解除后从冻结点继续爬，无跳变。
//
// 阻塞期间过渡时钟不推进，因此解除后的推进量只从解除时刻开始累积。
func TestRampR6ConstraintReleased(t *testing.T) {
	c := NewRampController()
	c.SetRunning(100)
	base := time.Now()
	c.SetTarget(200, 30, base)

	for i := 0; i <= 3; i++ {
		at := base.Add(time.Duration(i) * 10 * time.Second)
		if got := c.Tick(at, 100); got != 100 {
			t.Fatalf("阻塞期 t=%ds 期望 100，实际 %d", i*10, got)
		}
	}

	// t=40s 解除约束：从冻结点继续按原曲线爬（此时过渡时钟推进 10s）。
	got := c.Tick(base.Add(40*time.Second), unlimited)
	if got < 131 || got > 135 {
		t.Errorf("t=40s 期望约 133，实际 %d", got)
	}
	if got := c.Elapsed(); got != 10*time.Second {
		t.Errorf("过渡时钟 = %v, 期望 10s", got)
	}

	// 继续爬到终点，无跳变。
	if got := c.Tick(base.Add(60*time.Second), unlimited); got != 200 {
		t.Errorf("t=60s 期望 200，实际 %d", got)
	}
}

// TestRampR7ShrinkNotBlocked 验证：收缩方向不被约束阻挡。
func TestRampR7ShrinkNotBlocked(t *testing.T) {
	c := NewRampController()
	c.SetRunning(200)
	base := time.Now()
	c.SetTarget(100, 30, base)

	if got := c.Tick(base, 100); got != 200 {
		t.Errorf("起点期望 200（不被 allowed=100 拉到底），实际 %d", got)
	}
	if got := c.Tick(base.Add(15*time.Second), 100); got != 150 {
		t.Errorf("t=15s 期望 150，实际 %d", got)
	}
	if got := c.Tick(base.Add(30*time.Second), 100); got != 100 {
		t.Errorf("t=30s 期望 100，实际 %d", got)
	}
}

// TestRampR8Freeze 验证：冻结后期望值恒为当前瞬时值，不再增长。
func TestRampR8Freeze(t *testing.T) {
	c := NewRampController()
	c.SetRunning(150)
	base := time.Now()
	c.SetTarget(200, 30, base)
	c.Freeze(base)

	for _, d := range []time.Duration{time.Second, 10 * time.Second, 30 * time.Second} {
		if got := c.Tick(base.Add(d), unlimited); got != 150 {
			t.Errorf("冻结后 t=%v 期望 150，实际 %d", d, got)
		}
	}
	if !c.Frozen() {
		t.Error("冻结标记未生效")
	}
}

// TestRampR9ZeroDuration 验证：零过渡时长立即生效。
func TestRampR9ZeroDuration(t *testing.T) {
	c := NewRampController()
	c.SetRunning(100)
	base := time.Now()
	c.SetTarget(50, 0, base)

	if got := c.Tick(base, unlimited); got != 50 {
		t.Errorf("期望立即 50，实际 %d", got)
	}
}

// TestRampR10Rounding 验证：round(0.5) = 1 的取整规则。
func TestRampR10Rounding(t *testing.T) {
	c := NewRampController()
	base := time.Now()
	c.SetTarget(1, 10, base)

	if got := c.Tick(base.Add(5*time.Second), unlimited); got != 1 {
		t.Errorf("t=5s 期望 1，实际 %d", got)
	}
	if got := c.Tick(base.Add(10*time.Second), unlimited); got != 1 {
		t.Errorf("t=10s 期望 1，实际 %d", got)
	}
}

// TestRampClampOnlyInGrowingDirection 验证：只有增长方向才受 allowed 封顶。
//
// 增长方向在达到 allowed 后冻结过渡时钟（值收敛到 allowed）；
// 收缩方向完全不受 allowed 影响。
func TestRampClampOnlyInGrowingDirection(t *testing.T) {
	c := NewRampController()
	base := time.Now()
	c.SetTarget(100, 10, base)

	// 模拟 200ms 一拍的控制 tick。
	got := 0
	for i := 1; i <= 100; i++ {
		at := base.Add(time.Duration(i) * 200 * time.Millisecond)
		got = c.Tick(at, 30)
	}
	if got != 30 {
		t.Errorf("增长方向期望收敛到 allowed=30，实际 %d", got)
	}

	c2 := NewRampController()
	c2.SetRunning(100)
	c2.SetTarget(10, 10, base)
	for i := 1; i <= 100; i++ {
		at := base.Add(time.Duration(i) * 200 * time.Millisecond)
		got = c2.Tick(at, 30)
	}
	if got != 10 {
		t.Errorf("收缩方向期望 10（不受 allowed 影响），实际 %d", got)
	}
}

// TestRampNegativeDeltaIsClamped 验证：时钟回拨不会让过渡倒退。
func TestRampNegativeDeltaIsClamped(t *testing.T) {
	c := NewRampController()
	base := time.Now()
	c.SetTarget(100, 10, base)
	if got := c.Tick(base.Add(-5*time.Second), unlimited); got != 0 {
		t.Errorf("时钟回拨时期望 0，实际 %d", got)
	}
}
