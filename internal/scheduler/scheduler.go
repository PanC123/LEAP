package scheduler

import (
	"sync"
	"time"
)

// SlaveSpec 是参与分配的一个 slave。
type SlaveSpec struct {
	ID      string
	Weight  int
	Trusted bool
	Online  bool
	// OfflineQuota：掉线 slave 冻结的配额。掉线 slave 仍然参与权重分配，
	// 它的配额被「预留但不会执行」，从而总并发自然下降（共识 §2.5：掉线不重分配）。
	OfflineQuota int
	// LocalCap 是 slave 上报的本地上限；<= 0 表示未上报（按配额计）。
	LocalCap int
	// LimitReason 是 slave 上报的受限原因。
	LimitReason string
}

// Allocation 是一次分配的结果。
type Allocation struct {
	Target     int               // 用户设定的目标并发
	Quotas     map[string]int    // slaveID → 配额
	Achievable int               // Σ min(配额, slave 上报的本地上限)；slave 未上报时按配额计
	Reasons    map[string]string // slaveID → 受限原因
}

// Scheduler 维护调度状态，并在目标/权重变化时重新分配。
type Scheduler struct {
	mu       sync.Mutex
	target   int
	weights  map[string]int
	versions map[string]uint64
}

// New 创建调度器。
func New() *Scheduler {
	return &Scheduler{
		weights:  map[string]int{},
		versions: map[string]uint64{},
	}
}

// SetTarget 用户设定目标并发。
func (s *Scheduler) SetTarget(target int) {
	if target < 0 {
		target = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.target = target
}

// Target 返回当前目标并发。
func (s *Scheduler) Target() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.target
}

// SetWeight 设置某个 slave 的权重。
func (s *Scheduler) SetWeight(slaveID string, w int) {
	if w < 0 {
		w = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.weights[slaveID] = w
}

// EvenWeights 一键均分：把给定 slave 的权重全部设为 1。
func (s *Scheduler) EvenWeights(slaveIDs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range slaveIDs {
		s.weights[id] = 1
	}
}

// Weights 返回当前权重表（副本）。
func (s *Scheduler) Weights() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(s.weights))
	for k, v := range s.weights {
		out[k] = v
	}
	return out
}

// Allocate 计算一次分配。
//
// 权重以调度器内部保存的为准，未保存时回退到 spec 里的权重。
// 只有 trusted 的 slave 参与分配（pending 不接受指令）。
// 掉线的 trusted slave 仍然参与权重分配，但其配额被冻结为 OfflineQuota。
func (s *Scheduler) Allocate(specs []SlaveSpec) Allocation {
	s.mu.Lock()
	target := s.target
	stored := make(map[string]int, len(s.weights))
	for k, v := range s.weights {
		stored[k] = v
	}
	s.mu.Unlock()

	weights := map[string]int{}
	trusted := map[string]bool{}
	online := map[string]bool{}
	offlineQuota := map[string]int{}
	localCap := map[string]int{}
	reason := map[string]string{}

	for _, spec := range specs {
		w, ok := stored[spec.ID]
		if !ok {
			w = spec.Weight
		}
		if w < 0 {
			w = 0
		}
		weights[spec.ID] = w
		trusted[spec.ID] = spec.Trusted
		online[spec.ID] = spec.Online
		offlineQuota[spec.ID] = spec.OfflineQuota
		localCap[spec.ID] = spec.LocalCap
		reason[spec.ID] = spec.LimitReason
	}

	// 只有 trusted 的 slave 参与权重分配，避免 pending 节点抢走配额。
	active := map[string]int{}
	for id, w := range weights {
		if trusted[id] {
			active[id] = w
		}
	}

	quotas := Allocate(target, active)
	// 未参与分配的 slave 也要出现在结果里（配额为 0）。
	for id := range weights {
		if _, ok := quotas[id]; !ok {
			quotas[id] = 0
		}
	}

	achievable := 0
	reasons := map[string]string{}
	for id, quota := range quotas {
		if !trusted[id] {
			continue
		}
		if !online[id] {
			// 掉线：配额被预留但不会执行（不重分配给其他 slave）。
			quotas[id] = offlineQuota[id]
			continue
		}
		cap := localCap[id]
		if cap <= 0 {
			cap = quota // 未上报时按配额计
		}
		if cap < quota {
			achievable += cap
			if reason[id] != "" {
				reasons[id] = reason[id]
			}
			continue
		}
		achievable += quota
	}

	return Allocation{
		Target:     target,
		Quotas:     quotas,
		Achievable: achievable,
		Reasons:    reasons,
	}
}

// NextCommandVersion 为某个 slave 生成单调递增的指令版本号。
//
// 版本号用 **Unix 毫秒**打底，而不是单纯的内存自增计数：
// master 重启后自增计数会归零，而 slave 侧持久保留着上一次的 cmd_ack
// （如 4），新指令的 version=1 会被 slave 当作「重复指令」直接忽略 ——
// 表现为 master 重启后新建/停止任务全部无效。时间戳跨重启天然单调，
// 同一毫秒内多次下发再 +1 兜底。
func (s *Scheduler) NextCommandVersion(slaveID string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := uint64(time.Now().UnixMilli())
	if v <= s.versions[slaveID] {
		v = s.versions[slaveID] + 1
	}
	s.versions[slaveID] = v
	return v
}

// CommandVersion 返回当前的指令版本号（不递增）。
func (s *Scheduler) CommandVersion(slaveID string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.versions[slaveID]
}
