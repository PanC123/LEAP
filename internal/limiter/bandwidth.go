package limiter

import "sync"

// 带宽迟滞阈值。
const (
	// BandwidthLockRatio 是锁定阈值（80%）。
	BandwidthLockRatio = 0.80
	// BandwidthUnlockRatio 是解锁阈值（70%）。
	BandwidthUnlockRatio = 0.70
	// BandwidthWindowSamples 是 2 秒移动平均的采样窗口长度（1s 一拍 → 2 个样本）。
	BandwidthWindowSamples = 2
)

// BandwidthState 是带宽约束的当前状态。
//
// 单位：AvgBps 与 LimitBps 一律 **bit/s**（与 metrics 的 `_bps` 字段、协议里的
// BandwidthLimitBps 同量纲，可直接比较）。
type BandwidthState struct {
	Locked       bool    // true=锁定（并发不得上涨）
	AvgBps       float64 // 2s 移动平均（bit/s）
	LimitBps     uint64  // 阈值（bit/s）
	LockedAtConc int     // 锁定瞬间的实际并发
}

// BandwidthTracker 做网卡总流量（RX+TX）的 2 秒移动平均与迟滞判定。
//
// 迟滞带：≥80% 锁定，≤70% 解锁，70%~80% 保持现状（避免阈值附近抖动）。
type BandwidthTracker struct {
	mu           sync.Mutex
	limitBps     uint64
	samples      []float64
	locked       bool
	lockedAtConc int
}

// NewBandwidthTracker 创建带宽跟踪器。limitBps 为 0 表示不限流。
func NewBandwidthTracker(limitBps uint64) *BandwidthTracker {
	return &BandwidthTracker{
		limitBps: limitBps,
		samples:  make([]float64, 0, BandwidthWindowSamples),
	}
}

// SetLimit 更新限流阈值（0 = 不限流）。
func (t *BandwidthTracker) SetLimit(limitBps uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.limitBps = limitBps
}

// Observe 提交一次采样（**bit/s**，网卡总量），返回更新后的状态。
func (t *BandwidthTracker) Observe(nicBps float64, currentConcurrency int) BandwidthState {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.samples) == BandwidthWindowSamples {
		copy(t.samples, t.samples[1:])
		t.samples = t.samples[:BandwidthWindowSamples-1]
	}
	t.samples = append(t.samples, nicBps)

	avg := t.avgLocked()
	t.updateLockedState(avg, currentConcurrency)
	return t.stateLocked()
}

// State 返回当前状态（不产生新采样）。
func (t *BandwidthTracker) State() BandwidthState {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stateLocked()
}

// IsLocked 返回是否处于带宽锁定状态。
func (t *BandwidthTracker) IsLocked() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.locked
}

// avgLocked 计算移动平均（调用方需持有锁）。
func (t *BandwidthTracker) avgLocked() float64 {
	if len(t.samples) == 0 {
		return 0
	}
	var sum float64
	for _, v := range t.samples {
		sum += v
	}
	return sum / float64(len(t.samples))
}

// updateLockedState 按迟滞带更新锁定状态（调用方需持有锁）。
func (t *BandwidthTracker) updateLockedState(avgBps float64, currentConcurrency int) {
	if t.limitBps == 0 {
		// 不限流：解锁但不记录锁定点。
		t.locked = false
		return
	}
	ratio := avgBps / float64(t.limitBps)
	switch {
	case !t.locked && ratio >= BandwidthLockRatio:
		t.locked = true
		t.lockedAtConc = currentConcurrency
	case t.locked && ratio <= BandwidthUnlockRatio:
		t.locked = false
	}
}

// stateLocked 构造状态快照（调用方需持有锁）。
func (t *BandwidthTracker) stateLocked() BandwidthState {
	return BandwidthState{
		Locked:       t.locked,
		AvgBps:       t.avgLocked(),
		LimitBps:     t.limitBps,
		LockedAtConc: t.lockedAtConc,
	}
}
