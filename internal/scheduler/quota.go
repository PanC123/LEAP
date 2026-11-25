// Package scheduler 实现 master 侧的并发配额分配。
//
// 本包零内部依赖（只用标准库），master 负责把 Allocation 转成 protocol.Command。
package scheduler

import "sort"

// Allocate 按权重把 target 个并发分配给各 slave。
//
// 使用最大余数法：先取 floor，再把余数按小数部分从大到小分配；
// 小数部分相同时按 slaveID 字典序，保证结果确定性（同样的输入永远同样的输出）。
//
// 保证：若存在权重 > 0 的 slave，则 sum(结果) == target；权重 <= 0 的 slave 恒为 0。
// 当所有权重都为 0 时返回全 0（不报错，交给上层提示）。
func Allocate(target int, weights map[string]int) map[string]int {
	out := make(map[string]int, len(weights))
	for id := range weights {
		out[id] = 0
	}
	if target <= 0 || len(weights) == 0 {
		return out
	}

	ids := make([]string, 0, len(weights))
	for id := range weights {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	totalWeight := 0
	for _, id := range ids {
		if weights[id] > 0 {
			totalWeight += weights[id]
		}
	}
	if totalWeight == 0 {
		return out
	}

	type share struct {
		id   string
		base int
		frac float64
	}
	shares := make([]share, 0, len(ids))
	assigned := 0
	for _, id := range ids {
		w := weights[id]
		if w <= 0 {
			continue
		}
		exact := float64(target) * float64(w) / float64(totalWeight)
		base := int(exact)
		assigned += base
		shares = append(shares, share{id: id, base: base, frac: exact - float64(base)})
	}

	// 余数按小数部分降序分配；小数部分相同时按 slaveID 升序（保证确定性）。
	sort.SliceStable(shares, func(i, j int) bool {
		if shares[i].frac != shares[j].frac {
			return shares[i].frac > shares[j].frac
		}
		return shares[i].id < shares[j].id
	})
	remainder := target - assigned
	for i := 0; i < remainder && i < len(shares); i++ {
		shares[i].base++
	}
	for _, s := range shares {
		out[s.id] = s.base
	}
	return out
}
