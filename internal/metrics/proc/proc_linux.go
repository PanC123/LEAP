//go:build linux

package proc

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// /proc 文件路径。
const (
	procStatPath   = "/proc/stat"
	procMemPath    = "/proc/meminfo"
	procDiskPath   = "/proc/diskstats"
	procNetDevPath = "/proc/net/dev"
)

// sectorSize 是 /proc/diskstats 中扇区计数的字节数。
const sectorSize = 512

// sysNetPath 是网卡 sysfs 根目录（读取链路速率）。
const sysNetPath = "/sys/class/net"

// LinuxCollector 是 Linux 平台的 /proc 采集器。
type LinuxCollector struct {
	mu      sync.Mutex
	prevCPU cpuTimes
	prevDsk diskCounters
	prevNet netCounters
	prevAt  time.Time
	primed  bool
	// disk 是要监控的物理磁盘设备名（如 sda）；为空表示统计全部物理磁盘。
	disk string
	// nic 是要监控的网卡名（如 eth0、bond0）；为空表示统计全部非 lo 网卡。
	nic string
	// flows 为 true 时额外采集 TCP 连接方向流量（monitor 角色使用）。
	flows      bool
	flowPrev   map[string]flowCounter
	flowTotals map[string]uint64
	flowAt     time.Time
}

// NewCollector 创建当前平台的采集器（统计全部物理磁盘与全部非 lo 网卡）。
func NewCollector() (Collector, error) {
	return NewCollectorWithDevices("", "")
}

// NewCollectorWithDisk 创建只统计指定磁盘的采集器（网卡统计全部非 lo 网卡）。
func NewCollectorWithDisk(device string) (Collector, error) {
	return NewCollectorWithDevices(device, "")
}

// resolveDiskDevice 把 --disk 的常见写法解析成 /proc/diskstats 中的设备名。
//
// 支持物理整盘（sda、nvme0n1）、device-mapper 名（dm-35）、/dev/dm-35，
// 以及 LVM 常见的 /dev/mapper/<vg>-<lv>、/dev/<vg>/<lv> 符号链接。
func resolveDiskDevice(input string) (string, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return "", nil
	}
	cleaned := strings.TrimPrefix(raw, "/dev/")
	var candidates []string
	switch {
	case strings.HasPrefix(cleaned, "mapper/"):
		candidates = append(candidates, "/dev/"+cleaned)
	case strings.Contains(cleaned, "/"):
		candidates = append(candidates, "/dev/"+cleaned)
	default:
		// 优先按 LVM 名字尝试，再按物理设备尝试；最后允许直接是 dm-35。
		candidates = append(candidates, "/dev/mapper/"+cleaned, "/dev/"+cleaned, cleaned)
	}
	for _, candidate := range candidates {
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			continue
		}
		name := filepath.Base(resolved)
		if name != "" {
			if _, err := os.Stat(filepath.Join(sysBlockPath, name)); err == nil {
				return name, nil
			}
		}
	}
	if !strings.Contains(cleaned, "/") {
		if _, err := os.Stat(filepath.Join(sysBlockPath, cleaned)); err == nil {
			return cleaned, nil
		}
	}
	return "", fmt.Errorf("无法解析磁盘 %q", input)
}

// NewCollectorWithDevices 创建可指定磁盘与网卡的采集器。
//
// disk/nic 为空表示统计全部（磁盘排除分区、网卡排除 lo）。
// 设备名会与 /proc/diskstats、/proc/net/dev 做**精确匹配**；磁盘允许 /dev/ 前缀。
// nic 写错时在启动阶段直接报错，避免用户以为在监控而实际全是 0。
func NewCollectorWithDevices(disk, nic string) (Collector, error) {
	disk = strings.TrimSpace(disk)
	if disk != "" {
		// 允许 sda、dm-35、/dev/dm-35、/dev/mapper/<vg>-<lv>、/dev/<vg>/<lv>。
		// 解析失败时保留去掉 /dev/ 的旧行为，避免环境差异导致启动失败。
		if resolved, err := resolveDiskDevice(disk); err == nil {
			disk = resolved
		} else {
			disk = strings.TrimPrefix(disk, "/dev/")
		}
	}
	nic = strings.TrimSpace(nic)
	if nic != "" {
		if _, err := os.Stat(filepath.Join(sysNetPath, nic)); err != nil {
			return nil, fmt.Errorf("网卡 %q 不存在（可用 ip link 查看接口名）: %w", nic, err)
		}
	}
	return &LinuxCollector{disk: disk, nic: nic}, nil
}

// EnableFlows 开启 TCP 连接方向流量采集（monitor 角色）。
func (c *LinuxCollector) EnableFlows() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flows = true
	c.flowPrev = map[string]flowCounter{}
	c.flowTotals = map[string]uint64{}
	c.flowAt = time.Time{}
}

// Collect 采集一次样本。
func (c *LinuxCollector) Collect() (Sample, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	var s Sample

	cpu, err := readCPUTimes()
	if err != nil {
		return s, err
	}
	mem, err := readMemInfo()
	if err != nil {
		return s, err
	}
	s.MemTotalBytes = mem.total
	s.MemUsedBytes = mem.total - mem.available
	if s.MemUsedBytes < 0 {
		s.MemUsedBytes = 0
	}
	s.MemCacheBytes = mem.cache
	s.MemBufferBytes = mem.buffer
	s.MemAnonBytes = mem.anon
	s.MemSlabBytes = mem.slab
	s.MemSharedBytes = mem.shared
	s.MemSwapTotalBytes = mem.swapTotal
	s.MemSwapUsedBytes = mem.swapTotal - mem.swapFree

	disk, err := readDiskCounters(c.disk)
	if err != nil {
		return s, err
	}
	net, err := readNetCounters(c.nic)
	if err != nil {
		return s, err
	}

	if c.primed {
		dt := now.Sub(c.prevAt).Seconds()
		if dt > 0 {
			s.CPUPercent = cpu.percent(c.prevCPU)
			s.CPUUserPercent = cpu.userPercent(c.prevCPU)
			s.CPUNicePercent = cpu.nicePercent(c.prevCPU)
			s.CPUSystemPercent = cpu.systemPercent(c.prevCPU)
			s.CPUIowaitPercent = cpu.iowaitPercent(c.prevCPU)
			s.CPUIdlePercent = cpu.idlePercent(c.prevCPU)
			s.CPUSoftIrqPercent = cpu.softirqPercent(c.prevCPU)

			s.DiskReadBps = disk.readBps(c.prevDsk, dt)
			s.DiskWriteBps = disk.writeBps(c.prevDsk, dt)
			s.DiskIOUtilPercent = disk.utilPercent(c.prevDsk, dt)
			s.DiskIOMs = disk.busyMsDelta(c.prevDsk)
			s.DiskAwaitMs = disk.awaitMs(c.prevDsk)
			s.DiskReadOps = disk.readOpsDelta(c.prevDsk)
			s.DiskWriteOps = disk.writeOpsDelta(c.prevDsk)
			s.DiskReadIops = float64(s.DiskReadOps) / dt
			s.DiskWriteIops = float64(s.DiskWriteOps) / dt

			s.NetRxBps = net.rxBps(c.prevNet, dt)
			s.NetTxBps = net.txBps(c.prevNet, dt)
			s.NetRxBpsByIface = net.rxBpsByIface(c.prevNet, dt)
			s.NetTxBpsByIface = net.txBpsByIface(c.prevNet, dt)

			// 各接口利用率 = (RX+TX)/链路速率；bond 自动回退到 slave 速率之和。
			ifaces := map[string]struct{}{}
			for name := range s.NetRxBpsByIface {
				ifaces[name] = struct{}{}
			}
			for name := range s.NetTxBpsByIface {
				ifaces[name] = struct{}{}
			}
			speeds := map[string]uint64{}
			utils := map[string]float64{}
			var totalSpeed uint64
			for name := range ifaces {
				speed := readIfaceSpeedBps(name)
				speeds[name] = speed
				totalSpeed += speed
				utils[name] = netUtilPercent(s.NetRxBpsByIface[name]+s.NetTxBpsByIface[name], speed)
			}
			s.NetSpeedBpsByIface = speeds
			s.NetUtilPercentByIface = utils
			s.NetSpeedBps = totalSpeed
			s.NetUtilPercent = netUtilPercent(s.NetRxBps+s.NetTxBps, totalSpeed)
			if c.flows {
				s.Flows = c.collectFlows(now)
			}
		}
	}
	c.prevCPU = cpu
	c.prevDsk = disk
	c.prevNet = net
	c.prevAt = now
	c.primed = true
	return s, nil
}

// cpuTimes 是 /proc/stat 的 cpu 聚合行（单位：USER_HZ 累加值）。
type cpuTimes struct {
	total   float64
	user    float64
	nice    float64
	system  float64
	idle    float64
	iowait  float64
	irq     float64
	softirq float64
	steal   float64
}

// delta 返回本次相对上次各分项的差值与总差值。
func (t cpuTimes) delta(prev cpuTimes) (dt, dUser, dNice, dSys, dIdle, dIowait, dSoftirq float64) {
	dt = t.total - prev.total
	if dt <= 0 {
		return 0, 0, 0, 0, 0, 0, 0
	}
	return dt,
		t.user - prev.user,
		t.nice - prev.nice,
		t.system - prev.system,
		t.idle - prev.idle,
		t.iowait - prev.iowait,
		t.softirq - prev.softirq
}

// pct 把差值换算成占总量差值的百分比。
func pct(part, total float64) float64 {
	if total <= 0 {
		return 0
	}
	v := part / total * 100
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// percent 返回两次采样之间的全核利用率百分比（不含 idle 与 iowait）。
func (t cpuTimes) percent(prev cpuTimes) float64 {
	dt, _, _, _, dIdle, dIowait, _ := t.delta(prev)
	if dt <= 0 {
		return 0
	}
	busy := dt - dIdle - dIowait
	return pct(busy, dt)
}

// userPercent 返回 user 占比。
func (t cpuTimes) userPercent(prev cpuTimes) float64 {
	dt, dUser, _, _, _, _, _ := t.delta(prev)
	return pct(dUser, dt)
}

// nicePercent 返回 nice 占比。
func (t cpuTimes) nicePercent(prev cpuTimes) float64 {
	dt, _, dNice, _, _, _, _ := t.delta(prev)
	return pct(dNice, dt)
}

// systemPercent 返回 system 占比。
func (t cpuTimes) systemPercent(prev cpuTimes) float64 {
	dt, _, _, dSys, _, _, _ := t.delta(prev)
	return pct(dSys, dt)
}

// iowaitPercent 返回 iowait 占比。
func (t cpuTimes) iowaitPercent(prev cpuTimes) float64 {
	dt, _, _, _, _, dIowait, _ := t.delta(prev)
	return pct(dIowait, dt)
}

// idlePercent 返回 idle 占比。
func (t cpuTimes) idlePercent(prev cpuTimes) float64 {
	dt, _, _, _, dIdle, _, _ := t.delta(prev)
	return pct(dIdle, dt)
}

// softirqPercent 返回 softirq 占比。
func (t cpuTimes) softirqPercent(prev cpuTimes) float64 {
	dt, _, _, _, _, _, dSoftirq := t.delta(prev)
	return pct(dSoftirq, dt)
}

// readCPUTimes 解析 /proc/stat 的 cpu 聚合行。
func readCPUTimes() (cpuTimes, error) {
	f, err := os.Open(procStatPath)
	if err != nil {
		return cpuTimes{}, fmt.Errorf("打开 %s 失败: %w", procStatPath, err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 {
			continue
		}
		// 顺序：user nice system idle iowait irq softirq steal ...
		vals := make([]float64, 8)
		for i := 0; i < 8; i++ {
			v, err := strconv.ParseFloat(fields[i+1], 64)
			if err != nil {
				continue
			}
			vals[i] = v
		}
		t := cpuTimes{
			user:    vals[0],
			nice:    vals[1],
			system:  vals[2],
			idle:    vals[3],
			iowait:  vals[4],
			irq:     vals[5],
			softirq: vals[6],
			steal:   vals[7],
		}
		t.total = vals[0] + vals[1] + vals[2] + vals[3] + vals[4] + vals[5] + vals[6] + vals[7]
		return t, nil
	}
	if err := scanner.Err(); err != nil {
		return cpuTimes{}, fmt.Errorf("读取 %s 失败: %w", procStatPath, err)
	}
	return cpuTimes{}, fmt.Errorf("%s 中未找到 cpu 聚合行", procStatPath)
}

// memInfo 是 /proc/meminfo 的关键字段（字节）。
type memInfo struct {
	total     uint64
	available uint64
	cache     uint64
	buffer    uint64
	anon      uint64
	slab      uint64
	shared    uint64
	swapTotal uint64
	swapFree  uint64
}

// readMemInfo 解析 /proc/meminfo。
func readMemInfo() (memInfo, error) {
	f, err := os.Open(procMemPath)
	if err != nil {
		return memInfo{}, fmt.Errorf("打开 %s 失败: %w", procMemPath, err)
	}
	defer f.Close()

	var m memInfo
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			m.total = parseKB(fields[1])
		case "MemAvailable:":
			m.available = parseKB(fields[1])
		case "Cached:":
			m.cache = parseKB(fields[1])
		case "Buffers:":
			m.buffer = parseKB(fields[1])
		case "AnonPages:":
			m.anon = parseKB(fields[1])
		case "Slab:":
			m.slab = parseKB(fields[1])
		case "Shmem:":
			m.shared = parseKB(fields[1])
		case "SwapTotal:":
			m.swapTotal = parseKB(fields[1])
		case "SwapFree:":
			m.swapFree = parseKB(fields[1])
		}
	}
	if err := scanner.Err(); err != nil {
		return memInfo{}, fmt.Errorf("读取 %s 失败: %w", procMemPath, err)
	}
	if m.total == 0 {
		return memInfo{}, fmt.Errorf("%s 中未找到 MemTotal", procMemPath)
	}
	return m, nil
}

// parseKB 把 /proc/meminfo 中的 kB 数值转换为字节。
func parseKB(raw string) uint64 {
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0
	}
	return v * 1024
}

// diskCounters 是块设备的累计计数。
// readDiskCounters 汇总 /proc/diskstats 的读写字节与 IO 计数。
//
// 只统计**物理磁盘**（跳过分区名，如 sda1），避免分区与整盘重复计数。
// device 非空时只统计该设备（精确匹配设备名）。
func readDiskCounters(device string) (diskCounters, error) {
	f, err := os.Open(procDiskPath)
	if err != nil {
		return diskCounters{}, fmt.Errorf("打开 %s 失败: %w", procDiskPath, err)
	}
	defer f.Close()

	var out diskCounters
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 14 {
			continue
		}
		name := fields[2]
		// 默认跳过内存设备、回环设备、dm 设备与分区，避免重复计数。
		// 显式指定 --disk 时允许选中 dm/分区，便于监控 LVM 逻辑卷。
		if strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "loop") {
			continue
		}
		if isPartitionName(name) && name != device {
			continue
		}
		if strings.HasPrefix(name, "dm-") && name != device {
			continue
		}
		// 指定了监控磁盘：只保留该设备。
		if device != "" && name != device {
			continue
		}
		readOps, err1 := strconv.ParseUint(fields[3], 10, 64)
		sectorsRead, err2 := strconv.ParseUint(fields[5], 10, 64)
		writeOps, err3 := strconv.ParseUint(fields[7], 10, 64)
		sectorsWritten, err4 := strconv.ParseUint(fields[9], 10, 64)
		busyMs, err5 := strconv.ParseUint(fields[12], 10, 64)
		weightedMs, err6 := strconv.ParseUint(fields[13], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil {
			continue
		}
		out.readBytes += sectorsRead * sectorSize
		out.writeBytes += sectorsWritten * sectorSize
		out.readOps += readOps
		out.writeOps += writeOps
		out.busyMs += busyMs
		out.weightedMs += weightedMs
	}
	if err := scanner.Err(); err != nil {
		return diskCounters{}, fmt.Errorf("读取 %s 失败: %w", procDiskPath, err)
	}
	return out, nil
}

// sysBlockPath 是块设备的 sysfs 根目录。
const sysBlockPath = "/sys/class/block"

// partitionNamePattern 是 sysfs 不可用时的兜底规则。
//
// 不能简单判断「名字以数字结尾」：nvme0n1、mmcblk0 这类**整盘**也以数字结尾，
// 那样会把整块 NVMe/MMC 盘误当成分区跳过，磁盘指标恒为 0。
var partitionNamePattern = regexp.MustCompile(
	`^(sd[a-z]+|vd[a-z]+|hd[a-z]+|xvd[a-z]+)[0-9]+$` + // sda1 / vda1 / xvda1
		`|^nvme[0-9]+n[0-9]+p[0-9]+$` + // nvme0n1p1
		`|^mmcblk[0-9]+p[0-9]+$` + // mmcblk0p1
		`|^md[0-9]+p[0-9]+$`) // md0p1

// isPartitionName 判断 /proc/diskstats 中的设备名是否为分区。
//
// 首选 sysfs：/sys/class/block/<name>/partition 存在即为分区
// （整盘 nvme0n1 没有该文件，其分区 nvme0n1p1 有）；sysfs 不可用时按命名规则兜底。
func isPartitionName(name string) bool {
	if name == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(sysBlockPath, name, "partition")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(sysBlockPath, name)); err == nil {
		// 块设备存在但没有 partition 文件 → 整盘。
		return false
	}
	return partitionNamePattern.MatchString(name)
}

type flowCounter struct {
	sent  uint64
	recv  uint64
	local string
	peer  string
}

// collectFlows 用 ss -tinp 读取每个 TCP 连接的累计字节并做差分。
//
// 口径以 monitor 所在主机为本地视角：
//   - inbound：source=peer, destination=local，bytes_received
//   - outbound：source=local, destination=peer，bytes_sent
//
// 返回的是最近一个采样间隔的速率 Top（以及该方向自采集器启动以来的累计字节）。
func (c *LinuxCollector) collectFlows(now time.Time) []Flow {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ss", "-tinp").Output()
	if err != nil {
		return nil
	}
	current := map[string]flowCounter{}
	var local, peer string
	var sent, recv uint64
	flush := func() {
		if local == "" || peer == "" {
			return
		}
		if strings.HasPrefix(peer, "0.0.0.0:") || strings.HasPrefix(peer, "[::]:") || peer == "*:*" {
			return
		}
		lhost, lport := splitSSAddr(local)
		phost, pport := splitSSAddr(peer)
		// 过滤回环/链路本地与 LEAP master 控制端口，避免内部流量淹没真实客户端 Top。
		if isLocalAddr(lhost) || isLocalAddr(phost) || lport == "18080" || pport == "18080" {
			return
		}
		current[local+"\x00"+peer] = flowCounter{sent: sent, recv: recv, local: local, peer: peer}
		local, peer, sent, recv = "", "", 0, 0
	}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, " ") {
			flush()
			fields := strings.Fields(line)
			if len(fields) < 5 || fields[0] == "State" || fields[0] == "Netid" {
				continue
			}
			local = fields[3]
			peer = fields[4]
			continue
		}
		fields := strings.Fields(line)
		for _, f := range fields {
			switch {
			case strings.HasPrefix(f, "bytes_sent:"):
				sent, _ = strconv.ParseUint(strings.TrimPrefix(f, "bytes_sent:"), 10, 64)
			case strings.HasPrefix(f, "bytes_received:"):
				recv, _ = strconv.ParseUint(strings.TrimPrefix(f, "bytes_received:"), 10, 64)
			}
		}
	}
	flush()

	dt := now.Sub(c.flowAt).Seconds()
	if c.flowAt.IsZero() || dt <= 0 {
		dt = 1
	}
	merged := map[string]*Flow{}
	add := func(direction, source, destination string, delta uint64) {
		if delta == 0 {
			return
		}
		key := direction + "\x00" + source + "\x00" + destination
		f := merged[key]
		if f == nil {
			f = &Flow{Direction: direction, Source: source, Destination: destination}
			merged[key] = f
		}
		f.Bps += float64(delta) * 8 / dt
		f.Bytes += delta
	}
	for key, cur := range current {
		prev := c.flowPrev[key]
		sentDelta := diffCounter(cur.sent, prev.sent)
		recvDelta := diffCounter(cur.recv, prev.recv)
		add("inbound", cur.peer, cur.local, recvDelta)
		add("outbound", cur.local, cur.peer, sentDelta)
	}
	c.flowPrev = current
	c.flowAt = now
	flows := make([]Flow, 0, len(merged))
	for _, f := range merged {
		flows = append(flows, *f)
	}
	sort.Slice(flows, func(i, j int) bool { return flows[i].Bps > flows[j].Bps })
	if len(flows) > 50 {
		flows = flows[:50]
	}
	return flows
}

func diffCounter(cur, prev uint64) uint64 {
	if cur < prev {
		return cur
	}
	return cur - prev
}

func isLocalAddr(host string) bool {
	h := strings.ToLower(host)
	return h == "127.0.0.1" || h == "::1" || strings.HasPrefix(h, "::ffff:127.") ||
		h == "localhost" || strings.HasPrefix(h, "169.254.")
}

// splitSSAddr 拆分 ss 的 host:port（兼容 [IPv6]:port）。
func splitSSAddr(addr string) (string, string) {
	if strings.HasPrefix(addr, "[") {
		if i := strings.LastIndex(addr, "]:"); i > 0 {
			return addr[1:i], addr[i+2:]
		}
	}
	host, port, err := net.SplitHostPort(addr)
	if err == nil {
		return host, port
	}
	if i := strings.LastIndex(addr, ":"); i > 0 {
		return addr[:i], addr[i+1:]
	}
	return addr, ""
}

// readIfaceSpeedBps 读取网卡链路速率（bit/s）。
//
// /sys/class/net/<iface>/speed 的单位是 Mbps；bond 接口在部分驱动上该文件为 0/不可读，
// 此时回退到 /sys/class/net/<bond>/bonding/slaves，把各 slave 速率相加。
// 速率未知返回 0（利用率也显示 0，而不是猜一个假值）。
func readIfaceSpeedBps(iface string) uint64 {
	if iface == "" {
		return 0
	}
	if raw, err := os.ReadFile(filepath.Join(sysNetPath, iface, "speed")); err == nil {
		if mbps, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); err == nil && mbps > 0 {
			return uint64(mbps) * 1_000_000
		}
	}
	// bond 回退：slaves 文件是空格分隔的接口名。
	if raw, err := os.ReadFile(filepath.Join(sysNetPath, iface, "bonding", "slaves")); err == nil {
		var sum uint64
		for _, slave := range strings.Fields(string(raw)) {
			sum += readIfaceSpeedBps(slave)
		}
		if sum > 0 {
			return sum
		}
	}
	return 0
}

// readNetCounters 汇总 /proc/net/dev 的收发字节计数，并保留按接口的明细。
//
// device 非空时只统计该接口；为空时统计全部非 lo 接口。
func readNetCounters(device string) (netCounters, error) {
	f, err := os.Open(procNetDevPath)
	if err != nil {
		return netCounters{}, fmt.Errorf("打开 %s 失败: %w", procNetDevPath, err)
	}
	defer f.Close()

	out := netCounters{byIface: map[string]ifaceCounters{}}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		colon := strings.Index(line, ":")
		if colon < 0 {
			continue // 跳过表头行。
		}
		name := strings.TrimSpace(line[:colon])
		fields := strings.Fields(line[colon+1:])
		if len(fields) < 9 {
			continue
		}
		// 未指定接口时跳过回环；显式指定 lo 时保留（便于本地回环测试）。
		if device == "" && name == "lo" {
			continue
		}
		if device != "" && name != device {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out.rxBytes += rx
		out.txBytes += tx
		out.byIface[name] = ifaceCounters{rxBytes: rx, txBytes: tx}
	}
	if err := scanner.Err(); err != nil {
		return netCounters{}, fmt.Errorf("读取 %s 失败: %w", procNetDevPath, err)
	}
	return out, nil
}
