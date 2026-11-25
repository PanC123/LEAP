package slave

import (
	"math"
	"sync"
	"time"
)

// RampController 是并发过渡控制器。
//
// 实现架构文档 §4.3 的伪码，逐条对应：
//   - 过渡起点是**当前实际并发**的瞬时值，不是上一轮的起点，也不是全局统一起点；
//   - 增长方向被本地约束挡住时**冻结过渡时钟**，避免约束解除瞬间出现并发跳变；
//   - 收缩方向不受约束阻挡（否则用户调低并发时会瞬间掉到约束值）。
type RampController struct {
	mu          sync.Mutex
	running     int           // 实际并发 = 活跃槽位数
	quota       int           // master 下发的配额（= rampTo 的来源）
	rampFrom    float64       // 本轮过渡起点（= 收到指令时的瞬时实际并发）
	rampTo      float64       // 本轮过渡终点
	rampElapsed time.Duration // 已推进的过渡时长（被约束阻塞时不推进）
	rampDur     time.Duration
	lastTick    time.Time
	frozen      bool // 停止：不再增删槽位
}

// NewRampController 创建过渡控制器。
func NewRampController() *RampController {
	return &RampController{}
}

// SetTarget 接受新的目标并发与过渡时长。
//
// 以**当前实际并发**（running，瞬时值）为新起点重置过渡。
func (c *RampController) SetTarget(target int, rampSecs int, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	a0 := float64(c.running) // ← 瞬时实际并发
	c.rampFrom = a0
	c.rampTo = float64(target)
	c.rampElapsed = 0
	c.rampDur = time.Duration(rampSecs) * time.Second
	c.lastTick = now
	c.quota = target
	c.frozen = false
}

// Tick 推进一帧，返回期望槽位数。
//
// allowed 是 slave 本地三项约束算出的上限（>= 0）。
func (c *RampController) Tick(now time.Time, allowed int) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	dt := now.Sub(c.lastTick)
	if dt < 0 {
		dt = 0
	}
	c.lastTick = now

	// ① 停止态：不增不减，等在途请求自然结束
	if c.frozen {
		return c.running
	}

	// ② 无过渡时长：立即生效
	if c.rampDur <= 0 {
		return c.clamp(c.rampTo, allowed)
	}

	// ③ 计算「推进后」的曲线值
	nextElapsed := c.rampElapsed + dt
	if nextElapsed > c.rampDur {
		nextElapsed = c.rampDur
	}
	next := c.interp(nextElapsed)

	growing := c.rampTo > c.rampFrom // 本轮过渡方向：增长 or 收缩

	// ④ 【关键】增长方向被本地约束挡住 → 冻结过渡时钟，不推进
	if growing && float64(allowed) < next {
		cur := c.interp(c.rampElapsed) // 冻结在当前瞬时值
		return c.clamp(cur, allowed)
	}

	// ⑤ 推进过渡时钟
	c.rampElapsed = nextElapsed
	return c.clamp(c.interp(c.rampElapsed), allowed)
}

// Freeze 冻结过渡（优雅停止）：立即停止增长，已发出的请求跑完。
func (c *RampController) Freeze(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.interp(c.rampElapsed)
	c.rampFrom = v
	c.rampTo = v
	c.rampElapsed = 0
	c.rampDur = 0
	c.frozen = true
	c.lastTick = now
}

// Running 返回当前实际并发。
func (c *RampController) Running() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running
}

// SetRunning 由执行器在增删槽位后回写实际并发。
func (c *RampController) SetRunning(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n < 0 {
		n = 0
	}
	c.running = n
}

// Quota 返回 master 下发的配额。
func (c *RampController) Quota() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.quota
}

// Frozen 返回是否处于冻结（停止）状态。
func (c *RampController) Frozen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.frozen
}

// Elapsed 返回已推进的过渡时长（测试与诊断用）。
func (c *RampController) Elapsed() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rampElapsed
}

// interp 是线性插值。
func (c *RampController) interp(elapsed time.Duration) float64 {
	if c.rampDur <= 0 {
		return c.rampTo
	}
	t := float64(elapsed) / float64(c.rampDur)
	if t > 1 {
		t = 1
	}
	if t < 0 {
		t = 0
	}
	return c.rampFrom + (c.rampTo-c.rampFrom)*t
}

// clamp 把曲线值转成整数槽位数，并施加约束。
//
// 只在【增长方向】施加 allowed 封顶；收缩方向不受约束阻挡
// （否则用户调低并发时会瞬间掉到约束值，破坏过渡语义）。
func (c *RampController) clamp(desired float64, allowed int) int {
	v := int(math.Floor(desired + 0.5)) // 四舍五入
	if v < 0 {
		v = 0
	}
	if c.rampTo > c.rampFrom && v > allowed {
		v = allowed
	}
	return v
}
