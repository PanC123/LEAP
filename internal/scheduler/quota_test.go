package scheduler

import (
	"math/rand"
	"testing"
)

// TestAllocateWeightedSplit 验证：target=100、权重{2,1} → {67,33} 且和 == 100。
func TestAllocateWeightedSplit(t *testing.T) {
	got := Allocate(100, map[string]int{"slave1": 2, "slave2": 1})
	if got["slave1"] != 67 || got["slave2"] != 33 {
		t.Errorf("分配结果 = %v, 期望 {slave1:67, slave2:33}", got)
	}
	sum := 0
	for _, v := range got {
		sum += v
	}
	if sum != 100 {
		t.Errorf("配额和 = %d, 期望 100", sum)
	}
}

// TestAllocateEqualWeights 验证：target=100、权重{1,1,1} → {34,33,33}。
func TestAllocateEqualWeights(t *testing.T) {
	got := Allocate(100, map[string]int{"a": 1, "b": 1, "c": 1})
	if got["a"] != 34 || got["b"] != 33 || got["c"] != 33 {
		t.Errorf("分配结果 = %v, 期望 {a:34, b:33, c:33}", got)
	}
}

// TestAllocateZeroWeightSlave 验证：权重为 0 的 slave 恒为 0。
func TestAllocateZeroWeightSlave(t *testing.T) {
	got := Allocate(100, map[string]int{"a": 3, "b": 0})
	if got["b"] != 0 {
		t.Errorf("权重 0 的 slave 配额 = %d, 期望 0", got["b"])
	}
	if got["a"] != 100 {
		t.Errorf("分配结果 = %v, 期望 a 拿到全部配额", got)
	}
}

// TestAllocateAllZeroWeights 验证：所有权重为 0 → 全 0 且不 panic。
func TestAllocateAllZeroWeights(t *testing.T) {
	got := Allocate(100, map[string]int{"a": 0, "b": 0})
	if got["a"] != 0 || got["b"] != 0 {
		t.Errorf("分配结果 = %v, 期望全 0", got)
	}
}

// TestAllocateIsDeterministic 验证：同一输入多次调用结果完全一致。
func TestAllocateIsDeterministic(t *testing.T) {
	weights := map[string]int{"a": 5, "b": 3, "c": 2, "d": 1}
	first := Allocate(97, weights)
	for i := 0; i < 50; i++ {
		got := Allocate(97, weights)
		for id, v := range first {
			if got[id] != v {
				t.Fatalf("第 %d 次分配结果不一致: %v != %v", i, got, first)
			}
		}
	}
}

// TestAllocateSumEqualsTarget 验证：100 组随机用例下配额和恒等于 target。
func TestAllocateSumEqualsTarget(t *testing.T) {
	rng := rand.New(rand.NewSource(20261125))
	for i := 0; i < 100; i++ {
		n := 1 + rng.Intn(8)
		weights := map[string]int{}
		for j := 0; j < n; j++ {
			id := string(rune('a'+j)) + "_slave"
			weights[id] = rng.Intn(10)
		}
		target := rng.Intn(1000)
		got := Allocate(target, weights)
		sum := 0
		for _, v := range got {
			sum += v
		}
		hasPositive := false
		for _, w := range weights {
			if w > 0 {
				hasPositive = true
			}
		}
		if !hasPositive {
			if sum != 0 {
				t.Errorf("用例 %d: 全 0 权重时配额和 = %d, 期望 0", i, sum)
			}
			continue
		}
		if sum != target {
			t.Errorf("用例 %d: 配额和 = %d, 期望 %d（权重 %v）", i, sum, target, weights)
		}
	}
}

// TestAllocateNegativeAndZeroTarget 验证：非正目标返回全 0。
func TestAllocateNegativeAndZeroTarget(t *testing.T) {
	got := Allocate(0, map[string]int{"a": 1})
	if got["a"] != 0 {
		t.Errorf("目标为 0 时配额 = %v, 期望全 0", got)
	}
	got = Allocate(-5, map[string]int{"a": 1})
	if got["a"] != 0 {
		t.Errorf("目标为负时配额 = %v, 期望全 0", got)
	}
}

// TestSchedulerAllocateSkipsUntrusted 验证：pending slave 不参与分配。
func TestSchedulerAllocateSkipsUntrusted(t *testing.T) {
	s := New()
	s.SetTarget(100)
	s.SetWeight("trusted", 1)
	s.SetWeight("pending", 1)

	alloc := s.Allocate([]SlaveSpec{
		{ID: "trusted", Trusted: true, Online: true},
		{ID: "pending", Trusted: false, Online: true},
	})
	if alloc.Quotas["trusted"] != 100 {
		t.Errorf("trusted 配额 = %d, 期望 100", alloc.Quotas["trusted"])
	}
	if alloc.Quotas["pending"] != 0 {
		t.Errorf("pending 配额 = %d, 期望 0", alloc.Quotas["pending"])
	}
	if alloc.Achievable != 100 {
		t.Errorf("可达成并发 = %d, 期望 100", alloc.Achievable)
	}
}

// TestSchedulerOfflineQuotaIsFrozen 验证：掉线 slave 的配额被冻结、不转移给其他 slave。
func TestSchedulerOfflineQuotaIsFrozen(t *testing.T) {
	s := New()
	s.SetTarget(100)
	s.SetWeight("a", 1)
	s.SetWeight("b", 1)

	alloc := s.Allocate([]SlaveSpec{
		{ID: "a", Trusted: true, Online: true},
		{ID: "b", Trusted: true, Online: false, OfflineQuota: 50},
	})
	if alloc.Quotas["b"] != 50 {
		t.Errorf("掉线 slave 配额 = %d, 期望冻结为 50", alloc.Quotas["b"])
	}
	if alloc.Quotas["a"] != 50 {
		t.Errorf("在线 slave 配额 = %d, 期望 50（剩余配额不自动重分配）", alloc.Quotas["a"])
	}
	if alloc.Achievable != 50 {
		t.Errorf("可达成并发 = %d, 期望 50（掉线配额不计入）", alloc.Achievable)
	}
}

// TestSchedulerAchievableUsesLocalCap 验证：可达成并发 = Σ min(配额, 本地上限)。
func TestSchedulerAchievableUsesLocalCap(t *testing.T) {
	s := New()
	s.SetTarget(100)
	s.SetWeight("a", 1)
	s.SetWeight("b", 1)

	alloc := s.Allocate([]SlaveSpec{
		{ID: "a", Trusted: true, Online: true, LocalCap: 30, LimitReason: "disk"},
		{ID: "b", Trusted: true, Online: true},
	})
	if alloc.Quotas["a"] != 50 || alloc.Quotas["b"] != 50 {
		t.Errorf("配额 = %v, 期望 {a:50, b:50}", alloc.Quotas)
	}
	if alloc.Achievable != 80 {
		t.Errorf("可达成并发 = %d, 期望 80", alloc.Achievable)
	}
	if alloc.Reasons["a"] != "disk" {
		t.Errorf("受限原因 = %v, 期望 a 为 disk", alloc.Reasons)
	}
}

// TestSchedulerCommandVersionIncrements 验证：指令版本号单调递增。
func TestSchedulerCommandVersionIncrements(t *testing.T) {
	s := New()
	first := s.NextCommandVersion("a")
	second := s.NextCommandVersion("a")
	if second != first+1 {
		t.Errorf("指令版本号 = %d → %d, 期望递增 1", first, second)
	}
	if s.CommandVersion("a") != second {
		t.Errorf("CommandVersion = %d, 期望 %d", s.CommandVersion("a"), second)
	}
}

// TestSchedulerEvenWeights 验证：一键均分把所有权重设为 1。
func TestSchedulerEvenWeights(t *testing.T) {
	s := New()
	s.SetWeight("a", 5)
	s.SetWeight("b", 9)
	s.EvenWeights([]string{"a", "b"})
	weights := s.Weights()
	if weights["a"] != 1 || weights["b"] != 1 {
		t.Errorf("权重 = %v, 期望均为 1", weights)
	}
}
