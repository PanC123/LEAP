/**
 * 历史采样点的回放聚合：把「每个 slave 一条采样点」转成「每个时刻一条聚合点」。
 *
 * ## 为什么必须聚合
 *
 * 采样点是**按 slave 落库**的（一条 = 一个 slave 在某一时刻的快照）。
 * 直接把采样点当序列点画，会得到严重错误的结果：
 *   - 9 个 slave 各上报一次 → 同一时刻出现 9 个点；
 *   - 曲线的「目标并发」显示的是**单个 slave 的配额**（如 10），而非总目标（90）；
 *   - 带宽/延迟会被重复画成锯齿。
 *
 * 所以回放必须**按时间戳分组，组内跨 slave 求和**：
 *   - 并发：各 slave 的 actual 之和 = 该时刻的总并发；
 *   - 目标并发：各 slave 的 target 之和 = 总目标；
 *   - 带宽：各 slave 的 upload/download_bps 之和 = 总带宽；
 *   - 延迟分位：**取组内最大值**（不是求和）—— 分位数不可加，
 *     多 slave 下用最慢的那个 slave 的 p95 作为整体 p95 是保守且有意义的口径。
 *
 * ## 角色分离
 *
 * worker（压测节点）与 monitor（监控节点）的采样点必须分开聚合：
 * 混在一起会让 monitor 的零值参与求和，把真实数据拉低。
 */
import { SampleRow } from '../api/client';

/** REPLAY_BUCKET_MS 是回放聚合的时间桶宽度（与实时 1Hz 采样对齐）。 */
export const REPLAY_BUCKET_MS = 1000;

/** RoleResolver 按 slave_id 返回其角色；未知返回 undefined。 */
export type RoleResolver = (slaveId: string) => string | undefined;

/** ReplayGroup 是某个时刻的聚合结果。 */
export interface ReplayGroup {
  /** 时间（epoch 毫秒）。 */
  ts: number;
  /** 各 slave 目标并发之和。 */
  target: number;
  /** 各 slave 实际并发之和。 */
  actual: number;
  /** 各 slave 上传速率之和（bit/s）。 */
  up: number;
  /** 各 slave 下载速率之和（bit/s）。 */
  down: number;
  /** 本桶完成的请求数（1s 时间桶 ≈ TPS；缺失桶为 0）。 */
  tps: number;
  /** 本桶尝试数（采样点存的是增量，直接求和即该秒尝试数）。 */
  attempts: number;
  /** 本桶失败数。 */
  failures: number;
  /** 本桶失败率（0-100，百分比）。 */
  failureRate: number;
  /** 组内最大的 p50（ms，per-slave，仅旧报告兜底用）。 */
  p50: number;
  /** 组内最大的 p95（ms，per-slave，仅旧报告兜底用）。 */
  p95: number;
  /** 组内最大的 p99（ms，per-slave，仅旧报告兜底用）。 */
  p99: number;
  /** 全局合并分位（所有 worker 的请求）；旧数据为 0。 */
  globalP50: number;
  globalP95: number;
  globalP99: number;
}

/** MonitorGroup 是某个时刻的 monitor 节点 OS 指标聚合。 */
export interface MonitorGroup {
  ts: number;
  /** 该时刻参与聚合的 monitor 节点数（百分比指标需要按它取均值）。 */
  nodes: number;
  /** 各 monitor 节点 CPU 利用率之和（%）；展示时除以 nodes 取均值。 */
  cpu: number;
  /** CPU user 分项之和（%）。 */
  cpuUser: number;
  /** CPU sys 分项之和（%）。 */
  cpuSys: number;
  /** CPU iowait 分项之和（%）。 */
  cpuIowait: number;
  /** CPU idle 分项之和（%）。 */
  cpuIdle: number;
  /** 内存已用（字节）。 */
  memUsed: number;
  /** 内存总量（字节）。 */
  memTotal: number;
  /** 内存缓存（字节）。 */
  memCache: number;
  /** 内存 buffer（字节）。 */
  memBuffer: number;
  /** 内存匿名页（字节）。 */
  memAnon: number;
  /** 内存 slab（字节）。 */
  memSlab: number;
  /** Swap 已用（字节）。 */
  memSwapUsed: number;
  /** Swap 总量（字节）。 */
  memSwapTotal: number;
  /** 磁盘 IO 利用率之和（%）。 */
  diskUtil: number;
  /** 磁盘读速率（bit/s）。 */
  diskRead: number;
  /** 磁盘写速率（bit/s）。 */
  diskWrite: number;
  /** 磁盘平均等待（ms）。 */
  diskAwait: number;
  /** 读 IOPS（次/秒）。 */
  diskReadIops: number;
  /** 写 IOPS（次/秒）。 */
  diskWriteIops: number;
  /** 网卡 RX（bit/s）。 */
  netRx: number;
  /** 网卡 TX（bit/s）。 */
  netTx: number;
  /** 网卡按接口的流向（bit/s）。 */
  netRxByIface: Record<string, number>;
  netTxByIface: Record<string, number>;
  /** 网卡利用率（%，各节点之和；展示时除以 nodes）。 */
  netUtil: number;
  /** 按接口的网卡利用率（%，各节点之和）。 */
  netUtilByIface: Record<string, number>;
}

/** ReplayMonitorNode 是单个 monitor 节点在回放时间轴上的实际值（非均值/求和）。 */
export interface ReplayMonitorNode {
  id: string;
  cpu: number[];
  memPercent: number[];
  diskUtil: number[];
  diskRead: number[];
  diskWrite: number[];
  diskAwait: number[];
  netRx: number[];
  netTx: number[];
  netUtil: number[];
}

/** ReplayResult 是回放聚合的完整结果。 */
export interface ReplayResult {
  /** 压测侧（worker）的聚合时序。 */
  worker: ReplayGroup[];
  /** 监控侧（monitor）的聚合时序（用于汇总/旧图表兜底）。 */
  monitor: MonitorGroup[];
  /** 各 monitor 节点的实际时序（与实时监控一致，按节点展示）。 */
  monitorNodes: ReplayMonitorNode[];
  /** 被丢弃的采样点数（monitor 或无负载信号）。 */
  skipped: number;
  /** 是否为精确筛选（后端已落 slave_id）。 */
  exact: boolean;
}

/**
 * hasSawtooth 判断并发序列是否出现「锯齿」。
 *
 * **锯齿的确切签名**：序列**中途**从 0 反弹回非 0 —— 说明序列里混进了
 * 不属于本节点的采样点（典型的：monitor 的零值点与 worker 的点交错）。
 *
 * 两种**不能**误判为锯齿的情况：
 *   ① **初始爬坡**：任务刚启动时并发从 0 爬升（0,0,3,5,6,7,8,10…）。
 *      这是真实行为，不是锯齿。
 *   ② **停止收敛**：任务停止时并发单调降到 0（…10,8,5,1,0,0）。
 *      这是一向下降，也不是锯齿。
 *
 * 所以判据是「**在此之前已经出现过非 0** 的 0→非0 反弹」：
 * 初始爬坡之前全是 0，不算；中途掉到 0 又跳起来，才算。
 *
 * 注意：**不能用「回落幅度 > 1」判定** —— 停止收敛本身就有大幅回落。
 *
 * @param actuals 按时间升序的并发序列
 */
export function hasSawtooth(actuals: number[]): boolean {
  let seenNonZero = false;
  for (let i = 0; i < actuals.length; i++) {
    const v = actuals[i];
    if (v === 0) {
      continue;
    }
    // 从 0 反弹回非 0：若此前已出现过非 0，说明不是初始爬坡 → 锯齿。
    if (i > 0 && actuals[i - 1] === 0 && seenNonZero) {
      return true;
    }
    seenNonZero = true;
  }
  return false;
}

/** hasLoadSignal 判断采样点是否带有负载信号。 */
function hasLoadSignal(row: SampleRow): boolean {
  return (
    row.target_concurrency > 0 ||
    row.actual_concurrency > 0 ||
    row.upload_bps > 0 ||
    row.download_bps > 0 ||
    row.attempts_total > 0
  );
}

/** num 从可能 undefined 的 JSON 值里取数字，缺省为 0。 */
function num(v: unknown): number {
  return typeof v === 'number' && Number.isFinite(v) ? v : 0;
}

/**
 * buildReplay 把采样点按时间戳分组，做跨 slave 聚合。
 *
 * @param rows 原始采样点（按时间升序）
 * @param resolveRole 按 slave_id 查角色；查不到返回 undefined
 */
export function buildReplay(rows: SampleRow[], resolveRole: RoleResolver): ReplayResult {
  // 采样点按 slave 分别落库，且各 slave 的上报时间通常相差几十~几百毫秒。
  // 若按**精确时间戳**分组，同一秒内两个 slave 会变成两个点，曲线里每个点只有
  // 单个 slave 的配额/带宽（看起来像「目标 1、实际 1」交替），与实时快照
  // （master 汇总所有 slave）明显不一致。
  //
  // 因此按 1 秒时间桶聚合：同一秒内每个 slave 只取**最新一条**（瞬时字段不能累加），
  // 再在同一桶内跨 slave 求和。这样历史回放与实时曲线的口径一致。
  const workerBuckets = new Map<number, Map<string, SampleRow>>();
  const monitorBuckets = new Map<number, Map<string, SampleRow>>();
  const monitorNodeBuckets = new Map<string, Map<number, SampleRow>>();
  let skipped = 0;
  let exact = true;
  let legacySeq = 0;

  for (const row of rows) {
    const ts = Date.parse(row.ts);
    if (Number.isNaN(ts)) {
      continue;
    }
    const bucket = Math.floor(ts / REPLAY_BUCKET_MS) * REPLAY_BUCKET_MS;
    const role = row.slave_id ? resolveRole(row.slave_id) : undefined;

    // 角色已知是 monitor → 归入监控侧聚合。
    if (role === 'monitor') {
      const bucketMap = monitorBuckets.get(bucket) ?? new Map<string, SampleRow>();
      // 同一 slave 在同一秒内上报多次时取最后一条，避免瞬时值被重复累加。
      bucketMap.set(row.slave_id, row);
      monitorBuckets.set(bucket, bucketMap);

      const nodeBuckets = monitorNodeBuckets.get(row.slave_id) ?? new Map<number, SampleRow>();
      nodeBuckets.set(bucket, row);
      monitorNodeBuckets.set(row.slave_id, nodeBuckets);
      continue;
    }

    // 角色未知（slave 已下线/被清理）→ 保留真实数据比丢弃安全。
    // 无 slave_id 且完全无负载信号 → 丢弃（老数据兜底）。
    if (!row.slave_id) {
      exact = false;
      if (!hasLoadSignal(row)) {
        skipped++;
        continue;
      }
    }

    const bucketMap = workerBuckets.get(bucket) ?? new Map<string, SampleRow>();
    // 无 slave_id 的老数据没有去重键：每条单独计数（老库每个任务每秒只有一条）。
    const key = row.slave_id || `legacy-${legacySeq++}`;
    bucketMap.set(key, row);
    workerBuckets.set(bucket, bucketMap);
  }

  // 回放时间轴必须补齐 1s 空桶：各 slave 的上报时刻天然错开，如果只画有样本的桶，
  // 某个 slave 在某一秒没有样本就会被当成 0，曲线出现规律性的锯齿/断点。
  // 这里用「每个 slave 最近一次样本」跨桶延续，得到与实时 1Hz 曲线一致的连续序列。
  const observedBuckets = Array.from(new Set([...workerBuckets.keys(), ...monitorBuckets.keys()])).sort(
    (a, b) => a - b,
  );
  const grid: number[] = [];
  if (observedBuckets.length > 0) {
    const start = observedBuckets[0];
    const end = observedBuckets[observedBuckets.length - 1];
    // 防御异常长的任务：1s 网格最多 20000 个点（约 5.5 小时），超出则退回真实桶。
    if ((end - start) / REPLAY_BUCKET_MS + 1 <= 20000) {
      for (let t = start; t <= end; t += REPLAY_BUCKET_MS) {
        grid.push(t);
      }
    } else {
      grid.push(...observedBuckets);
    }
  }

  const workerGroups = new Map<number, ReplayGroup>();
  const latestWorker = new Map<string, SampleRow>();
  for (const bucket of grid) {
    const bucketMap = workerBuckets.get(bucket);
    // TPS / 失败率都是「本桶增量」，不能把上一桶的增量延续下来。
    let tps = 0;
    let attempts = 0;
    let failures = 0;
    if (bucketMap) {
      for (const [key, row] of bucketMap) {
        if (row.slave_id) {
          latestWorker.set(key, row);
        }
        tps += row.completed_ok;
        attempts += row.attempts_total;
        failures += row.attempts_failed;
      }
    }
    const g = emptyWorkerGroup(bucket);
    g.tps = tps;
    g.attempts = attempts;
    g.failures = failures;
    g.failureRate = attempts > 0 ? Math.min(100, (failures / attempts) * 100) : 0;
    // 老数据没有 slave_id，无法跨桶延续；只保留当前桶里的行。
    const rowsForGroup: SampleRow[] = Array.from(latestWorker.values());
    if (bucketMap) {
      for (const row of bucketMap.values()) {
        if (!row.slave_id) {
          rowsForGroup.push(row);
        }
      }
    }
    for (const row of rowsForGroup) {
      g.target += row.target_concurrency;
      g.actual += row.actual_concurrency;
      g.up += row.upload_bps;
      g.down += row.download_bps;
      // 分位数不可加：取组内最大值作为整体分位（历史数据只存了各 slave 分位）。
      if (row.p50_ms > g.p50) {
        g.p50 = row.p50_ms;
      }
      if (row.p95_ms > g.p95) {
        g.p95 = row.p95_ms;
      }
      if (row.p99_ms > g.p99) {
        g.p99 = row.p99_ms;
      }
      if ((row.global_p50_ms ?? 0) > g.globalP50) {
        g.globalP50 = row.global_p50_ms ?? 0;
      }
      if ((row.global_p95_ms ?? 0) > g.globalP95) {
        g.globalP95 = row.global_p95_ms ?? 0;
      }
      if ((row.global_p99_ms ?? 0) > g.globalP99) {
        g.globalP99 = row.global_p99_ms ?? 0;
      }
    }
    workerGroups.set(bucket, g);
  }

  const monitorGroups = new Map<number, MonitorGroup>();
  const latestMonitor = new Map<string, SampleRow>();
  if (monitorBuckets.size > 0) {
    for (const bucket of grid) {
      const bucketMap = monitorBuckets.get(bucket);
      if (bucketMap) {
        for (const [key, row] of bucketMap) {
          latestMonitor.set(key, row);
        }
      }
      const g = emptyMonitorGroup(bucket);
      for (const row of latestMonitor.values()) {
        const detail = (row as unknown as { os_detail?: Record<string, unknown> }).os_detail ?? {};
        g.nodes++;
        g.cpu += num(row.cpu_percent);
        g.memUsed += row.mem_used_bytes;
        // 磁盘速率在 sample 表里是**独立列**（不是 os_detail 的键）。
        g.diskRead += num(row.disk_read_bps);
        g.diskWrite += num(row.disk_write_bps);
        g.netRx += num(row.nic_rx_bps) || num(detail.net_rx_bps);
        g.netTx += num(row.nic_tx_bps) || num(detail.net_tx_bps);
        g.netUtil += num(detail.net_util_percent);
        for (const [iface, v] of Object.entries(
          (detail.net_util_percent_by_iface as Record<string, number>) ?? {},
        )) {
          g.netUtilByIface[iface] = (g.netUtilByIface[iface] ?? 0) + num(v);
        }
        g.diskUtil += num(detail.disk_io_util_percent);
        g.diskAwait += num(detail.disk_await_ms);
        g.diskReadIops += num(detail.disk_read_iops);
        g.diskWriteIops += num(detail.disk_write_iops);
        g.cpuUser += num(detail.cpu_user_percent);
        g.cpuSys += num(detail.cpu_system_percent);
        g.cpuIowait += num(detail.cpu_iowait_percent);
        g.cpuIdle += num(detail.cpu_idle_percent);
        g.memTotal += num(detail.mem_total_bytes);
        g.memCache += num(detail.mem_cache_bytes);
        g.memBuffer += num(detail.mem_buffer_bytes);
        g.memAnon += num(detail.mem_anon_bytes);
        g.memSlab += num(detail.mem_slab_bytes);
        g.memSwapUsed += num(detail.mem_swap_used_bytes);
        g.memSwapTotal += num(detail.mem_swap_total_bytes);
        for (const [iface, v] of Object.entries(
          (detail.net_rx_bps_by_iface as Record<string, number>) ?? {},
        )) {
          g.netRxByIface[iface] = (g.netRxByIface[iface] ?? 0) + num(v);
        }
        for (const [iface, v] of Object.entries(
          (detail.net_tx_bps_by_iface as Record<string, number>) ?? {},
        )) {
          g.netTxByIface[iface] = (g.netTxByIface[iface] ?? 0) + num(v);
        }
      }
      monitorGroups.set(bucket, g);
    }
  }

  const sortedMonitor = sortGroups(monitorGroups);
  const monitorTs = sortedMonitor.map((g) => g.ts);
  const monitorNodes: ReplayMonitorNode[] = Array.from(monitorNodeBuckets.keys())
    .sort()
    .map((id) => {
      const byBucket = monitorNodeBuckets.get(id) ?? new Map<number, SampleRow>();
      const values = (pick: (row: SampleRow, detail: Record<string, unknown>) => number) => {
        let last: SampleRow | undefined;
        return monitorTs.map((ts) => {
          const row = byBucket.get(ts);
          if (row) {
            last = row;
          }
          if (!last) {
            return 0;
          }
          const detail = (last as unknown as { os_detail?: Record<string, unknown> }).os_detail ?? {};
          return pick(last, detail);
        });
      };
      return {
        id,
        cpu: values((row) => num(row.cpu_percent)),
        memPercent: values((row, detail) => {
          const total = num(detail.mem_total_bytes);
          return total > 0 ? (num(row.mem_used_bytes) / total) * 100 : 0;
        }),
        diskUtil: values((_row, detail) => num(detail.disk_io_util_percent)),
        diskRead: values((row) => num(row.disk_read_bps)),
        diskWrite: values((row) => num(row.disk_write_bps)),
        diskAwait: values((_row, detail) => num(detail.disk_await_ms)),
        netRx: values((row, detail) => num(row.nic_rx_bps) || num(detail.net_rx_bps)),
        netTx: values((row, detail) => num(row.nic_tx_bps) || num(detail.net_tx_bps)),
        netUtil: values((_row, detail) => num(detail.net_util_percent)),
      };
    });

  return {
    worker: sortGroups(workerGroups),
    monitor: sortedMonitor,
    monitorNodes,
    skipped,
    exact,
  };
}

/** emptyWorkerGroup 构造一个空的压测侧聚合点。 */
function emptyWorkerGroup(ts: number): ReplayGroup {
  return {
    ts,
    target: 0,
    actual: 0,
    up: 0,
    down: 0,
    tps: 0,
    attempts: 0,
    failures: 0,
    failureRate: 0,
    p50: 0,
    p95: 0,
    p99: 0,
    globalP50: 0,
    globalP95: 0,
    globalP99: 0,
  };
}

/** emptyMonitorGroup 构造一个空的监控侧聚合点。 */
function emptyMonitorGroup(ts: number): MonitorGroup {
  return {
    ts,
    nodes: 0,
    cpu: 0,
    cpuUser: 0,
    cpuSys: 0,
    cpuIowait: 0,
    cpuIdle: 0,
    memUsed: 0,
    memTotal: 0,
    memCache: 0,
    memBuffer: 0,
    memAnon: 0,
    memSlab: 0,
    memSwapUsed: 0,
    memSwapTotal: 0,
    diskUtil: 0,
    diskRead: 0,
    diskWrite: 0,
    diskAwait: 0,
    diskReadIops: 0,
    diskWriteIops: 0,
    netRx: 0,
    netTx: 0,
    netRxByIface: {},
    netTxByIface: {},
    netUtil: 0,
    netUtilByIface: {},
  };
}

/** sortGroups 把 map 转成按时间升序的数组。 */
function sortGroups<T extends { ts: number }>(m: Map<number, T>): T[] {
  return Array.from(m.values()).sort((a, b) => a.ts - b.ts);
}
