/**
 * 时序数据派生：把 SSE 帧流转换成图表可直接消费的结构。
 *
 * 所有派生都是**纯函数 + 后端原始计数**：
 *   - 带宽：直接取 slave 上报的速率（bit/s）；
 *   - 各类聚合：按角色（worker/monitor）分组后求和。
 * 绝不推算、补齐或编造任何后端没给的数据。
 *
 * **角色分离的语义**（重要）：
 *   - worker（压测节点）：带宽图展示**压测流量**（上传/下载速率）；
 *   - monitor（监控节点）：带宽图展示**网卡流量**（rx/tx），它的上传/下载恒为 0。
 * 两者混在一张图里会出现「一半的带永远是 0」，既误导又占空间，故分开成两张图。
 */
import { Frame, SliceSample } from '../state/live';

/** WINDOW_MS 是时序图保留的时间窗口（10 分钟）。 */
export const WINDOW_MS = 10 * 60 * 1000;

/** sliceSeries 是单个 slave 的带宽序列。 */
export interface SliceSeries {
  /** slave id（内部键）。 */
  id: string;
  /** 展示名称（自定义名 > 主机名 > id）。 */
  label: string;
  /** 角色：worker | monitor。 */
  role: string;
  /** 上传速率（bit/s），与 ts 对齐。 */
  up: number[];
  /** 下载速率（bit/s），与 ts 对齐。 */
  down: number[];
}

/** trimFrames 截取最近 windowMs 毫秒内的帧。 */
export function trimFrames(frames: Frame[], windowMs = WINDOW_MS): Frame[] {
  if (frames.length === 0) {
    return frames;
  }
  const cutoff = frames[frames.length - 1].ts - windowMs;
  let start = 0;
  while (start < frames.length && frames[start].ts < cutoff) {
    start += 1;
  }
  return start === 0 ? frames : frames.slice(start);
}

/**
 * buildSliceSeries 把帧流拆成各 slave 的带宽序列。
 *
 * 时间轴以所有 slave 出现过的并集为准；某个 slave 在某帧缺席时填 0，
 * 这样曲线不会因为 slave 上下线而错位。
 */
export function buildSliceSeries(frames: Frame[]): { ts: number[]; slices: SliceSeries[] } {
  const ts = frames.map((f) => f.ts);
  const ids = new Set<string>();
  for (const f of frames) {
    for (const id of Object.keys(f.slices)) {
      ids.add(id);
    }
  }
  const slices: SliceSeries[] = Array.from(ids).map((id) => {
    // 用第一帧出现的采样确定元信息（角色与名称）。
    let label = id;
    let role = '';
    for (const f of frames) {
      const s = f.slices[id];
      if (s) {
        label = s.label || id;
        role = s.role || '';
        break;
      }
    }
    // monitor 节点不压测，它的上传/下载恒为 0；对它展示**网卡流量**才有意义
    // （RX 画在 0 轴下方、TX 画在上方，与压测侧的正负约定相反，这里保持
    // 「up=发送、down=接收」的直觉映射）。
    const isMonitor = role === 'monitor';
    return {
      id,
      label,
      role,
      up: frames.map((f) => (isMonitor ? (f.slices[id]?.netTx ?? 0) : (f.slices[id]?.up ?? 0))),
      down: frames.map((f) => (isMonitor ? (f.slices[id]?.netRx ?? 0) : (f.slices[id]?.dn ?? 0))),
    };
  });
  // 按 id 排序，保证堆叠顺序稳定（否则 slave 上下线会让带序跳动）。
  slices.sort((a, b) => a.id.localeCompare(b.id));
  return { ts, slices };
}

/**
 * filterSlices 按角色筛选 slave 序列。
 *
 * role 为空表示不限（返回全部）。
 */
export function filterSlices(slices: SliceSeries[], role: 'worker' | 'monitor' | ''): SliceSeries[] {
  if (!role) {
    return slices;
  }
  return slices.filter((s) => s.role === role);
}

/**
 * buildConcurrencySeries 构造目标/实际并发两条线。
 */
export function buildConcurrencySeries(frames: Frame[]): {
  ts: number[];
  target: number[];
  actual: number[];
} {
  return {
    ts: frames.map((f) => f.ts),
    target: frames.map((f) => f.target),
    actual: frames.map((f) => f.actual),
  };
}

/**
 * buildLatencySeries 构造 p50/p95/p99 延迟三条线。
 */
export function buildLatencySeries(frames: Frame[]): {
  ts: number[];
  p50: number[];
  p95: number[];
  p99: number[];
} {
  return {
    ts: frames.map((f) => f.ts),
    p50: frames.map((f) => f.p50),
    p95: frames.map((f) => f.p95),
    p99: frames.map((f) => f.p99),
  };
}

/**
 * buildTpsSeries 构造 TPS + 失败率曲线。
 *
 * 后端帧里的 completedOk / attemptsTotal / attemptsFailed 都是**累计值**：
 *   - TPS = 相邻帧 completedOk 的增量 / 时间；
 *   - 失败率 = 相邻帧 attemptsFailed 增量 / attemptsTotal 增量。
 * 两者都按帧间新增请求计算，避免把「启动前的累计失败」一直带入后续采样。
 */
export function buildTpsSeries(frames: Frame[]): {
  ts: number[];
  tps: number[];
  failureRate: number[];
} {
  const ts: number[] = [];
  const tps: number[] = [];
  const failureRate: number[] = [];
  for (let i = 1; i < frames.length; i += 1) {
    const prev = frames[i - 1];
    const cur = frames[i];
    const dt = (cur.ts - prev.ts) / 1000;
    if (dt <= 0) {
      continue;
    }
    const attempts = Math.max(0, cur.attemptsTotal - prev.attemptsTotal);
    const failed = Math.max(0, cur.attemptsFailed - prev.attemptsFailed);
    ts.push(cur.ts);
    tps.push(Math.max(0, (cur.completedOk - prev.completedOk) / dt));
    failureRate.push(attempts > 0 ? Math.min(100, (failed / attempts) * 100) : 0);
  }
  return { ts, tps, failureRate };
}

/**
 * buildThroughputSeries 构造上传/下载速率两条线（全局）。
 */
export function buildThroughputSeries(frames: Frame[]): {
  ts: number[];
  upload: number[];
  download: number[];
} {
  return {
    ts: frames.map((f) => f.ts),
    upload: frames.map((f) => f.uploadBps),
    download: frames.map((f) => f.downloadBps),
  };
}

/** MonitorNodeSeries 是单个 monitor 节点的一条指标序列。 */
export interface MonitorNodeSeries {
  /** slave id（内部唯一键；同名主机不能共用 ECharts 的 series id）。 */
  id: string;
  label: string;
  values: number[];
}

/**
 * MonitorSeries 是 monitor 节点侧的聚合时序（OS 指标）。
 */
export interface MonitorSeries {
  ts: number[];
  /** 各节点的 CPU 利用率（%）。 */
  cpu: MonitorNodeSeries[];
  /** 各节点的磁盘 IO 利用率（%util）。 */
  diskUtilByNode: MonitorNodeSeries[];
  /** 各节点的磁盘读/写速率（bit/s）。 */
  diskReadByNode: MonitorNodeSeries[];
  diskWriteByNode: MonitorNodeSeries[];
  /** 各节点的磁盘平均等待（ms）。 */
  diskAwaitByNode: MonitorNodeSeries[];
  /** 各节点的网卡 RX/TX（bit/s）。 */
  netRxByNode: MonitorNodeSeries[];
  netTxByNode: MonitorNodeSeries[];
  /** 各节点的网卡利用率（%）。 */
  netUtilByNode: MonitorNodeSeries[];
  /** 各节点的内存利用率（%）。 */
  memPercentByNode: MonitorNodeSeries[];
  /** CPU 分项：user / sys / iowait / idle（%，各节点均值）。 */
  cpuUser: number[];
  cpuSys: number[];
  cpuIowait: number[];
  cpuIdle: number[];
  /** 内存已用占总量比例（%）。 */
  memPercent: number[];
  /** 内存已用（字节）。 */
  memUsed: number[];
  /** 内存缓存（字节）。 */
  memCache: number[];
  /** 磁盘 IO 利用率（%，各节点均值）。 */
  diskUtil: number[];
  /** 磁盘读速率（bit/s）。 */
  diskRead: number[];
  /** 磁盘写速率（bit/s）。 */
  diskWrite: number[];
  /** 磁盘平均等待（毫秒，各节点均值）。 */
  diskAwait: number[];
  /** 读 IOPS（次/秒）。 */
  diskReadIops: number[];
  /** 写 IOPS（次/秒）。 */
  diskWriteIops: number[];
  /** 网卡 RX（bit/s）。 */
  netRx: number[];
  /** 网卡 TX（bit/s）。 */
  netTx: number[];
  /** 网卡按接口的流向（bit/s）：interface → 序列。 */
  netRxByIface: { iface: string; values: number[] }[];
  netTxByIface: { iface: string; values: number[] }[];
  /** 网卡利用率（%，各节点均值）。 */
  netUtil: number[];
  /** 按接口的网卡利用率（%，同接口跨节点均值）。 */
  netUtilByIface: { iface: string; values: number[] }[];
}

/** isMonitorSample 判断采样是否来自 monitor 节点。 */
function isMonitorSample(s: SliceSample | undefined): boolean {
  return !!s && s.role === 'monitor';
}

/**
 * buildMonitorSeries 构造 monitor 节点的 OS 指标时序。
 *
 * 聚合口径：
 *   - CPU 利用率：按**节点分组**输出（每个节点一条线），便于看出是哪个节点吃满；
 *   - CPU 分项 / 内存 / 磁盘：**全局求和**（分项是百分比构成，求和后各构成比才正确）；
 *   - 网卡流向：按**接口**分组输出（类似 iftop 的按网卡视角）。
 */
export function buildMonitorSeries(frames: Frame[]): MonitorSeries {
  const ts = frames.map((f) => f.ts);

  // 收集 monitor 节点 id 与接口名。
  const monitorIds = new Set<string>();
  const ifaces = new Set<string>();
  for (const f of frames) {
    for (const [id, s] of Object.entries(f.slices)) {
      if (!isMonitorSample(s)) {
        continue;
      }
      monitorIds.add(id);
      for (const iface of Object.keys(s.netRxByIface ?? {})) {
        ifaces.add(iface);
      }
      for (const iface of Object.keys(s.netTxByIface ?? {})) {
        ifaces.add(iface);
      }
    }
  }

  const ids = Array.from(monitorIds).sort();
  const ifaceList = Array.from(ifaces).sort();

  const baseLabelOf = (id: string) =>
    frames.find((f) => f.slices[id])?.slices[id]?.label ?? id;
  const labelCounts = new Map<string, number>();
  for (const id of ids) {
    const base = baseLabelOf(id);
    labelCounts.set(base, (labelCounts.get(base) ?? 0) + 1);
  }
  const labelOf = (id: string) => {
    const base = baseLabelOf(id);
    // 旧 monitor 记录与新记录可能使用同一主机名；给重复名称加 id 尾缀，
    // 既保证 ECharts series id 唯一，也让图例可区分。
    return (labelCounts.get(base) ?? 0) > 1 ? `${base} · ${id.slice(-6)}` : base;
  };
  const nodeSeries = (pick: (s: SliceSample) => number) =>
    ids.map((id) => ({
      id,
      label: labelOf(id),
      values: frames.map((f) => {
        const s = f.slices[id];
        return s ? pick(s) : 0;
      }),
    }));
  const cpu = nodeSeries((s) => s.cpu);

  const sum = (pick: (s: SliceSample) => number) =>
    frames.map((f) => {
      let total = 0;
      for (const id of ids) {
        const s = f.slices[id];
        if (s) {
          total += pick(s);
        }
      }
      return total;
    });

  // 百分比类指标跨节点取**均值**（求和会出现 200% 这类没有物理意义的刻度）；
  // 吞吐/字节类仍用 sum。
  const mean = (pick: (s: SliceSample) => number) =>
    frames.map((f) => {
      let total = 0;
      let n = 0;
      for (const id of ids) {
        const s = f.slices[id];
        if (s) {
          total += pick(s);
          n++;
        }
      }
      return n > 0 ? total / n : 0;
    });

  return {
    ts,
    cpu,
    cpuUser: mean((s) => s.cpuUser),
    cpuSys: mean((s) => s.cpuSys),
    cpuIowait: mean((s) => s.cpuIowait),
    cpuIdle: mean((s) => s.cpuIdle),
    memPercent: frames.map((f) => {
      let used = 0;
      let total = 0;
      for (const id of ids) {
        const s = f.slices[id];
        if (s) {
          used += s.memUsed;
          total += s.memTotal;
        }
      }
      return total > 0 ? (used / total) * 100 : 0;
    }),
    memPercentByNode: nodeSeries((s) => (s.memTotal > 0 ? (s.memUsed / s.memTotal) * 100 : 0)),
    memUsed: sum((s) => s.memUsed),
    memCache: sum((s) => s.memCache),
    diskUtil: mean((s) => s.diskUtil),
    diskUtilByNode: nodeSeries((s) => s.diskUtil),
    diskRead: sum((s) => s.diskRead),
    diskReadByNode: nodeSeries((s) => s.diskRead),
    diskWrite: sum((s) => s.diskWrite),
    diskWriteByNode: nodeSeries((s) => s.diskWrite),
    diskAwait: mean((s) => s.diskAwait),
    diskAwaitByNode: nodeSeries((s) => s.diskAwait),
    diskReadIops: sum((s) => s.diskReadIops),
    diskWriteIops: sum((s) => s.diskWriteIops),
    netRx: sum((s) => s.netRx),
    netRxByNode: nodeSeries((s) => s.netRx),
    netTx: sum((s) => s.netTx),
    netTxByNode: nodeSeries((s) => s.netTx),
    netRxByIface: ifaceList.map((iface) => ({
      iface,
      values: frames.map((f) => {
        let total = 0;
        for (const id of ids) {
          total += f.slices[id]?.netRxByIface?.[iface] ?? 0;
        }
        return total;
      }),
    })),
    netTxByIface: ifaceList.map((iface) => ({
      iface,
      values: frames.map((f) => {
        let total = 0;
        for (const id of ids) {
          total += f.slices[id]?.netTxByIface?.[iface] ?? 0;
        }
        return total;
      }),
    })),
    netUtil: mean((s) => s.netUtil),
    netUtilByNode: nodeSeries((s) => s.netUtil),
    netUtilByIface: ifaceList.map((iface) => ({
      iface,
      values: frames.map((f) => {
        let total = 0;
        let n = 0;
        for (const id of ids) {
          const v = f.slices[id]?.netUtilByIface?.[iface];
          if (typeof v === 'number') {
            total += v;
            n++;
          }
        }
        return n > 0 ? total / n : 0;
      }),
    })),
  };
}
