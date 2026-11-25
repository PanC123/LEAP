// Package proc 采集 slave 宿主机的 /proc 指标。
//
// 只读宿主视角，不做容器/cgroup 感知（共识 §4.1）。
// 采样开销极低：全部是文本文件读取 + 两次采样差分。
package proc

import "errors"

// ErrUnsupported 表示当前平台不支持 /proc 采集。
var ErrUnsupported = errors.New("当前平台不支持 /proc 指标采集")

// Sample 是一次采集的结果。
//
// 单位口径：**所有速率字段一律是 bit/s**（`_bps` 后缀的含义），
// 与 metrics.OSMetrics、limiter 的带宽阈值保持同一量纲，可直接比较。
type Sample struct {
	CPUPercent    float64
	MemTotalBytes uint64
	MemUsedBytes  uint64

	// CPU 细分（百分比，0-100，各项之和约等于 CPUPercent）。
	CPUUserPercent    float64
	CPUNicePercent    float64
	CPUSystemPercent  float64
	CPUIowaitPercent  float64
	CPUIdlePercent    float64
	CPUSoftIrqPercent float64

	// 内存细分（字节）。
	MemCacheBytes     uint64
	MemBufferBytes    uint64
	MemAnonBytes      uint64
	MemSlabBytes      uint64
	MemSharedBytes    uint64
	MemSwapTotalBytes uint64
	MemSwapUsedBytes  uint64

	// 磁盘 IO（全部块设备汇总）。
	DiskReadBps       float64 // bit/s
	DiskWriteBps      float64 // bit/s
	DiskIOUtilPercent float64 // 设备忙碌时间占比（%util，0-100）
	DiskIOMs          float64 // 设备累计忙碌毫秒
	DiskAwaitMs       float64 // 平均 IO 等待（毫秒）
	DiskReadOps       uint64  // 本拍读操作次数（增量）
	DiskWriteOps      uint64  // 本拍写操作次数（增量）
	DiskReadIops      float64 // 读 IOPS（次/秒）
	DiskWriteIops     float64 // 写 IOPS（次/秒）

	// 网卡汇总。
	NetRxBps float64
	NetTxBps float64

	// 网卡按接口的流向（bit/s），键为接口名（如 eth0）。
	NetRxBpsByIface map[string]float64
	NetTxBpsByIface map[string]float64

	// 网卡利用率（%，(RX+TX)/链路速率）。链路速率未知时为 0。
	NetUtilPercent        float64
	NetSpeedBps           uint64
	NetUtilPercentByIface map[string]float64
	NetSpeedBpsByIface    map[string]uint64

	// Flows 是 monitor 节点的 TCP 连接方向流量（仅 EnableFlows 后采集）。
	Flows []Flow
}

// Flow 是一条连接方向流量。
type Flow struct {
	Direction   string
	Source      string
	Destination string
	Bps         float64
	Bytes       uint64
}

// bitsPerByte 是字节与比特换算系数（速率统一用 bit/s）。
const bitsPerByte = 8

// diskCounters 是块设备的累计计数。
type diskCounters struct {
	readBytes  uint64
	writeBytes uint64
	readOps    uint64
	writeOps   uint64
	busyMs     uint64 // 设备忙碌时间（毫秒）
	weightedMs uint64 // 加权忙碌时间（毫秒，用于算 await）
}

// readBps 返回读速率（bit/s）。
func (d diskCounters) readBps(prev diskCounters, dt float64) float64 {
	return bytesToBits(rateOf(d.readBytes, prev.readBytes, dt))
}

// writeBps 返回写速率（bit/s）。
func (d diskCounters) writeBps(prev diskCounters, dt float64) float64 {
	return bytesToBits(rateOf(d.writeBytes, prev.writeBytes, dt))
}

// utilPercent 返回设备忙碌时间占比（%util，0-100）。
func (d diskCounters) utilPercent(prev diskCounters, dt float64) float64 {
	if dt <= 0 {
		return 0
	}
	var busyDelta uint64
	if d.busyMs > prev.busyMs {
		busyDelta = d.busyMs - prev.busyMs
	}
	v := float64(busyDelta) / (dt * 1000) * 100
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// busyMsDelta 返回本拍设备忙碌毫秒增量。
func (d diskCounters) busyMsDelta(prev diskCounters) float64 {
	if d.busyMs < prev.busyMs {
		return 0
	}
	return float64(d.busyMs - prev.busyMs)
}

// awaitMs 返回平均 IO 等待时间（毫秒）。
func (d diskCounters) awaitMs(prev diskCounters) float64 {
	if d.weightedMs < prev.weightedMs {
		return 0
	}
	dw := d.weightedMs - prev.weightedMs
	ops := d.readOpsDelta(prev) + d.writeOpsDelta(prev)
	if ops == 0 {
		return 0
	}
	return float64(dw) / float64(ops)
}

// readOpsDelta 返回读操作次数增量。
func (d diskCounters) readOpsDelta(prev diskCounters) uint64 {
	if d.readOps < prev.readOps {
		return 0
	}
	return d.readOps - prev.readOps
}

// writeOpsDelta 返回写操作次数增量。
func (d diskCounters) writeOpsDelta(prev diskCounters) uint64 {
	if d.writeOps < prev.writeOps {
		return 0
	}
	return d.writeOps - prev.writeOps
}

// netCounters 是网卡的累计字节计数（汇总与按接口）。
type netCounters struct {
	rxBytes uint64
	txBytes uint64
	byIface map[string]ifaceCounters
}

// ifaceCounters 是单个网卡的累计计数。
type ifaceCounters struct {
	rxBytes uint64
	txBytes uint64
}

// rxBps 返回接收速率（bit/s）。
func (n netCounters) rxBps(prev netCounters, dt float64) float64 {
	return bytesToBits(rateOf(n.rxBytes, prev.rxBytes, dt))
}

// txBps 返回发送速率（bit/s）。
func (n netCounters) txBps(prev netCounters, dt float64) float64 {
	return bytesToBits(rateOf(n.txBytes, prev.txBytes, dt))
}

// rxBpsByIface 返回各接口的接收速率（bit/s）。
func (n netCounters) rxBpsByIface(prev netCounters, dt float64) map[string]float64 {
	out := map[string]float64{}
	for name, cur := range n.byIface {
		p, ok := prev.byIface[name]
		if !ok {
			continue
		}
		out[name] = bytesToBits(rateOf(cur.rxBytes, p.rxBytes, dt))
	}
	return out
}

// txBpsByIface 返回各接口的发送速率（bit/s）。
func (n netCounters) txBpsByIface(prev netCounters, dt float64) map[string]float64 {
	out := map[string]float64{}
	for name, cur := range n.byIface {
		p, ok := prev.byIface[name]
		if !ok {
			continue
		}
		out[name] = bytesToBits(rateOf(cur.txBytes, p.txBytes, dt))
	}
	return out
}

// rateOf 计算两次累计值之间的速率（字节/s）。
func rateOf(cur, prev uint64, dt float64) float64 {
	if cur < prev || dt <= 0 {
		return 0
	}
	return float64(cur-prev) / dt
}

// bytesToBits 把字节/秒换算成比特/秒（`_bps` 后缀的统一口径）。
func bytesToBits(bytesPerSec float64) float64 {
	return bytesPerSec * bitsPerByte
}

// netUtilPercent 计算网卡利用率（0-100）。
//
// 口径是「双向带宽之和 / 链路速率」：压测上传与下载同时跑时，
// 两者都占用同一条链路。链路速率未知（0）时返回 0，而不是伪造 100%。
func netUtilPercent(rxPlusTxBps float64, speedBps uint64) float64 {
	if speedBps == 0 || rxPlusTxBps <= 0 {
		return 0
	}
	v := rxPlusTxBps / float64(speedBps) * 100
	if v > 100 {
		return 100
	}
	return v
}

// Collector 采集宿主机的 /proc 指标。
//
// 速率类字段需要两次采样做差分，因此首次采集的速率为 0。
type Collector interface {
	// Collect 采集一次样本。
	Collect() (Sample, error)
}
