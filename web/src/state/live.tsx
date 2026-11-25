/**
 * 实时数据中枢：把 SSE 推流转成「可直接喂给图表」的时序数据。
 *
 * 设计要点：
 *   1. **单一订阅**：整个应用只开一条 SSE 连接，页面通过 context 消费。
 *      旧实现里每个页面各自订阅 + 各自累积历史，切页即丢数据、且重复建立连接。
 *   2. **历史留存**：帧数组在 Provider 里滚动保留（默认 10 分钟 @1Hz），
 *      切页回来图表仍有连续曲线，不「一进页面就只有一根点」。
 *   3. **上下文拆分**：连接/slave/任务状态与逐帧时序分成两个 context，
 *      只有真正需要逐帧刷新的组件才订阅帧流，避免 1Hz 全文树重渲染。
 */
import { createContext, ReactNode, useContext, useEffect, useMemo, useRef, useState } from 'react';

import { MetricsSnapshot, Slave, TaskEvent } from '../api/client';
import { ConnectionState, subscribe } from '../api/stream';
import { slaveDisplayName } from '../lib/names';

/** MAX_FRAMES 是滚动保留的帧数（1Hz → 10 分钟）。 */
const MAX_FRAMES = 600;

/** SliceSample 是单个 slave 在某一帧的采样。 */
export interface SliceSample {
  /** 上传速率（bit/s，正值）。 */
  up: number;
  /** 下载速率（bit/s，正值；绘图时取负画在 0 轴下方）。 */
  dn: number;
  /** 累计尝试数。 */
  attempts: number;
  /** 累计完成成功数。 */
  completed: number;
  /** 累计字节数。 */
  bytes: number;
  /** 角色：worker（压测）或 monitor（监控）。 */
  role: string;
  /** 展示名称（自定义名 > 主机名 > id）。 */
  label: string;
  /** CPU 利用率（%）。 */
  cpu: number;
  /** CPU 分项（百分比）。 */
  cpuUser: number;
  cpuSys: number;
  cpuIowait: number;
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
  /** 磁盘 IO 利用率（%）。 */
  diskUtil: number;
  /** 磁盘读速率（bit/s）。 */
  diskRead: number;
  /** 磁盘写速率（bit/s）。 */
  diskWrite: number;
  /** 磁盘平均等待（毫秒）。 */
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
  /** 网卡利用率（%）。 */
  netUtil: number;
  /** 链路速率（bit/s）。 */
  netSpeed: number;
  /** 按接口的网卡利用率（%）。 */
  netUtilByIface: Record<string, number>;
  /** 按接口的链路速率（bit/s）。 */
  netSpeedByIface: Record<string, number>;
}

/** Frame 是一帧全局指标 + 各 slave 采样。 */
export interface Frame {
  /** 采样时刻（epoch ms）。 */
  ts: number;
  /** 目标并发。 */
  target: number;
  /** 实际并发。 */
  actual: number;
  /** 全局上传速率（bit/s）。 */
  uploadBps: number;
  /** 全局下载速率（bit/s）。 */
  downloadBps: number;
  /** 全局 p50 延迟（ms）。 */
  p50: number;
  /** 全局 p95 延迟（ms）。 */
  p95: number;
  /** 全局 p99 延迟（ms）。 */
  p99: number;
  /** 累计尝试数。 */
  attemptsTotal: number;
  /** 累计失败数。 */
  attemptsFailed: number;
  /** 累计完成数。 */
  completedOk: number;
  /** 各 slave 采样（key = slave id）。 */
  slices: Record<string, SliceSample>;
}

/** LiveMeta 是低频变化的状态（连接、slave 列表、任务状态）。 */
export interface LiveMeta {
  /** SSE 连接状态。 */
  connection: ConnectionState;
  /** 最新 slave 列表（含 pending / revoked）。 */
  slaves: Slave[];
  /** 最新任务状态事件。 */
  task: TaskEvent | null;
  /** 最新指标快照。 */
  snapshot: MetricsSnapshot | null;
  /**
   * 当前活动任务。
   *
   * 注意：SSE 的 `task` 事件**只在状态变化时推送**，浏览器若在任务启动之后
   * 才连上，就永远收不到该事件（实测：任务运行中侧边栏却显示「空闲」）。
   * 因此这里以 metrics 快照里的 `task_id` 为准 —— 它每帧都带，
   * 是「当前有没有任务在跑」的唯一可靠来源；
   * 再结合 `task` 事件补齐 kind/confirmed 等只有事件才有的字段。
   */
  activeTask: TaskEvent | null;
}

const MetaContext = createContext<LiveMeta | null>(null);
const FramesContext = createContext<Frame[]>([]);

/** LiveProvider 订阅 SSE 并维护实时数据。 */
export function LiveProvider(props: { children: ReactNode }): JSX.Element {
  const [meta, setMeta] = useState<LiveMeta>({
    connection: 'connecting',
    slaves: [],
    task: null,
    snapshot: null,
    activeTask: null,
  });
  const [frames, setFrames] = useState<Frame[]>([]);

  // 用 ref 保存上一帧，避免闭包里读到过期值（setFrames 是异步的）。
  const lastRef = useRef<Frame | null>(null);
  // 保存最近的 task 事件，用于给 activeTask 补齐只有事件才有的字段。
  const taskEventRef = useRef<TaskEvent | null>(null);

  useEffect(() => {
    const unsubscribe = subscribe({
      onState: (connection) => setMeta((prev) => (prev.connection === connection ? prev : { ...prev, connection })),
      onEvent: (type, data) => {
        if (type === 'metrics') {
          const snap = data as MetricsSnapshot;
          const ts = Date.parse(snap.ts);
          const slices: Record<string, SliceSample> = {};
          for (const s of snap.slaves ?? []) {
            const os = s.os ?? {};
            slices[s.id] = {
              up: s.bandwidth?.upload_bps ?? 0,
              dn: s.bandwidth?.download_bps ?? 0,
              attempts: s.load?.attempts_total ?? 0,
              completed: s.load?.completed_ok ?? 0,
              bytes: (s.load?.bytes_uploaded ?? 0) + (s.load?.bytes_downloaded ?? 0),
              role: s.role ?? '',
              label: slaveDisplayName(s),
              cpu: os.cpu_percent ?? 0,
              cpuUser: os.cpu_user_percent ?? 0,
              cpuSys: os.cpu_system_percent ?? 0,
              cpuIowait: os.cpu_iowait_percent ?? 0,
              cpuIdle: os.cpu_idle_percent ?? 0,
              memUsed: os.mem_used_bytes ?? 0,
              memTotal: os.mem_total_bytes ?? 0,
              memCache: os.mem_cache_bytes ?? 0,
              memBuffer: os.mem_buffer_bytes ?? 0,
              memAnon: os.mem_anon_bytes ?? 0,
              memSlab: os.mem_slab_bytes ?? 0,
              memSwapUsed: os.mem_swap_used_bytes ?? 0,
              memSwapTotal: os.mem_swap_total_bytes ?? 0,
              diskUtil: os.disk_io_util_percent ?? 0,
              diskRead: os.disk_read_bps ?? 0,
              diskWrite: os.disk_write_bps ?? 0,
              diskAwait: os.disk_await_ms ?? 0,
              diskReadIops: os.disk_read_iops ?? 0,
              diskWriteIops: os.disk_write_iops ?? 0,
              netRx: os.net_rx_bps ?? 0,
              netTx: os.net_tx_bps ?? 0,
              netRxByIface: os.net_rx_bps_by_iface ?? {},
              netTxByIface: os.net_tx_bps_by_iface ?? {},
              netUtil: os.net_util_percent ?? 0,
              netSpeed: os.net_speed_bps ?? 0,
              netUtilByIface: os.net_util_percent_by_iface ?? {},
              netSpeedByIface: os.net_speed_bps_by_iface ?? {},
            };
          }
          const frame: Frame = {
            ts: Number.isNaN(ts) ? Date.now() : ts,
            target: snap.target_concurrency ?? 0,
            actual: snap.actual_concurrency ?? 0,
            uploadBps: snap.upload_bps ?? 0,
            downloadBps: snap.download_bps ?? 0,
            p50: snap.p50_ms ?? 0,
            p95: snap.p95_ms ?? 0,
            p99: snap.p99_ms ?? 0,
            attemptsTotal: snap.attempts_total ?? 0,
            attemptsFailed: snap.attempts_failed ?? 0,
            completedOk: snap.completed_ok ?? 0,
            slices,
          };
          lastRef.current = frame;
          setFrames((prev) => {
            const next = prev.length >= MAX_FRAMES ? prev.slice(prev.length - MAX_FRAMES + 1) : prev.slice();
            next.push(frame);
            return next;
          });
          setMeta((prev) => {
            // 以快照里的 task_id 判定「当前是否有任务在跑」。
            const taskId = snap.task_id ?? '';
            const event = taskEventRef.current;
            // 快照有任务、但最近的事件不是这个任务（或根本没有事件）→ 说明
            // 浏览器连上来时任务已经在跑，需要用快照补一个最小可用的任务视图。
            const activeTask: TaskEvent | null = taskId
              ? event && event.id === taskId
                ? event
                : {
                    id: taskId,
                    kind: event?.kind ?? snap.task_kind ?? '',
                    status: 'running',
                    target_concurrency: snap.target_concurrency ?? 0,
                    confirmed: 0,
                    timed_out: 0,
                    error: '',
                  }
              : null;
            return { ...prev, snapshot: snap, activeTask };
          });
          return;
        }
        if (type === 'slaves') {
          const list = (data as Slave[]) ?? [];
          setMeta((prev) => ({ ...prev, slaves: list }));
          return;
        }
        if (type === 'task') {
          const ev = data as TaskEvent;
          taskEventRef.current = ev;
          setMeta((prev) => {
            // 事件与快照里的活动任务一致时直接采用事件的完整信息。
            const activeTask =
              prev.activeTask && prev.activeTask.id === ev.id
                ? ev
                : prev.activeTask
                  ? prev.activeTask
                  : ev;
            return { ...prev, task: ev, activeTask };
          });
        }
      },
    });
    return unsubscribe;
  }, []);

  const metaValue = useMemo<LiveMeta>(() => meta, [meta]);

  return (
    <MetaContext.Provider value={metaValue}>
      <FramesContext.Provider value={frames}>{props.children}</FramesContext.Provider>
    </MetaContext.Provider>
  );
}

/** useLiveMeta 订阅低频状态（连接状态、slave 列表、任务状态）。 */
export function useLiveMeta(): LiveMeta {
  const ctx = useContext(MetaContext);
  if (!ctx) {
    throw new Error('useLiveMeta 必须在 LiveProvider 内使用');
  }
  return ctx;
}

/** useLiveFrames 订阅逐帧时序（1Hz 更新，仅图表类组件使用）。 */
export function useLiveFrames(): Frame[] {
  return useContext(FramesContext);
}

/** useLastFrame 返回最新一帧（没有数据时为 null）。 */
export function useLastFrame(): Frame | null {
  const frames = useLiveFrames();
  return frames.length > 0 ? frames[frames.length - 1] : null;
}
