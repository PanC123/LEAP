/**
 * 历史报告页：任务列表 + 单任务详情。
 *
 * 路由：
 *   /reports        列表
 *   /reports/:id    详情（含按 slave 拆分的采样回放）
 *
 * 数据来源全部是后端接口：
 *   GET /api/v1/tasks                任务列表
 *   GET /api/v1/tasks/{id}           任务详情 + 汇总
 *   GET /api/v1/tasks/{id}/samples   时序采样点（用于回放曲线）
 */
import { useCallback, useEffect, useMemo, useState } from 'react';
import { useNavigate, useParams } from 'react-router-dom';

import { api, ApiError, SampleRow, Slave, TaskDetail, TaskRow } from '../api/client';
import { BandwidthStack, BandwidthSlice } from '../charts/BandwidthStack';
import { MonitorCharts } from '../charts/MonitorCharts';
import { TimeSeries } from '../charts/TimeSeries';
import { Column, DataTable, DescList, Notice, PageHeader, Panel, StatusBadge } from '../components/ui';
import {
  formatBytes,
  formatDuration,
  formatMs,
  formatNumber,
  formatRate,
  formatStatusCodes,
  formatTime,
  taskKindLabel,
} from '../lib/format';
import { confirmDialog } from '../lib/confirm';
import { exportCurrentPage } from '../lib/exportHtml';
import { slaveNameMap as slaveNameMapOf } from '../lib/names';
import { buildReplay } from '../lib/replay';
import { MonitorSeries } from '../lib/series';
import { useChartTheme } from '../state/theme';
import { useAutoDismiss } from '../lib/useAutoDismiss';

/** Reports 是历史报告页。 */
export default function Reports(): JSX.Element {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const theme = useChartTheme();

  const [tasks, setTasks] = useState<TaskRow[]>([]);
  const [detail, setDetail] = useState<TaskDetail | null>(null);
  const [samples, setSamples] = useState<SampleRow[]>([]);
  /** slave 列表：用于按 slave_id 判定采样点属于 monitor 还是压测节点。 */
  const [slaves, setSlaves] = useState<Slave[]>([]);
  const [error, setError] = useState('');
  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [bulkBusy, setBulkBusy] = useState(false);
  const [loading, setLoading] = useState(true);
  const [exporting, setExporting] = useState(false);

  const reloadList = useCallback(async () => {
    try {
      const rows = await api.tasks();
      setTasks(rows);
      setError('');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '加载任务列表失败');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void reloadList();
  }, [reloadList]);

  // slave 列表（含 role）：判断采样点归属需要它。列表页不需要，只在有任务详情时拉。
  useEffect(() => {
    if (!id) {
      return;
    }
    let cancelled = false;
    api
      .slaves()
      .then((rows) => {
        if (!cancelled) {
          setSlaves(rows);
        }
      })
      .catch(() => {
        // 拉不到就不按 slave_id 过滤，退回启发式判断。
      });
    return () => {
      cancelled = true;
    };
  }, [id]);

  // 打开详情时拉取任务详情与采样点。
  useEffect(() => {
    if (!id) {
      setDetail(null);
      setSamples([]);
      return;
    }
    let cancelled = false;
    setLoading(true);
    Promise.all([api.task(id), api.samples(id, { limit: 5000 })])
      .then(([d, s]) => {
        if (cancelled) {
          return;
        }
        setDetail(d);
        setSamples(s);
        setError('');
      })
      .catch((e) => {
        if (!cancelled) {
          setError(e instanceof ApiError ? e.message : '加载任务详情失败');
        }
      })
      .finally(() => {
        if (!cancelled) {
          setLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [id]);

  // 回放曲线：把采样点转成时序序列。
  //
  // 口径（**只用瞬时字段**，不做累加）：
  //   - upload_bps / download_bps / p95_ms / target_concurrency / actual_concurrency
  //     都是「每拍重算的瞬时值」，直接画即可；累加它们是错的。
  //   - attempts_total 等计数字段是「本拍增量」，本图不画（画出来是锯齿）。
  //
  // 采样点筛选见 lib/replay.ts：优先按 slave_id 精确排除 monitor 的点，
  // 后端尚未落 slave_id 时退回启发式。
  // slave id → 展示名称（图表图例与表格统一用它）。
  const slaveNameMap = useMemo(() => slaveNameMapOf(slaves), [slaves]);

  // 采样点必须严格落在任务 [started_at, ended_at] 内：
  // 历史回放不能在开始前/结束后继续画点（之前会把边界外采样也算进去）。
  const taskStart = detail?.task.started_at ? Date.parse(detail.task.started_at) : Number.NEGATIVE_INFINITY;
  const taskEndRaw = detail?.task.ended_at ?? detail?.summary?.ended_at ?? '';
  const taskEnd = taskEndRaw ? Date.parse(taskEndRaw) : Number.POSITIVE_INFINITY;
  const taskDuration = detail?.summary?.duration_sec ?? 0;
  const axisMin = Number.isFinite(taskStart) ? taskStart : undefined;
  const axisMax = Number.isFinite(taskEnd) ? taskEnd : undefined;
  const rangeSamples = useMemo(
    () =>
      samples.filter((s) => {
        const t = Date.parse(s.ts);
        return !Number.isNaN(t) && t >= taskStart && t <= taskEnd;
      }),
    [samples, taskStart, taskEnd],
  );

  // 历史带宽图复用实时 BandwidthStack：worker 用上传/下载，monitor 用网卡 TX/RX。
  const historicalBandwidth = useMemo(() => {
    const roleOf = new Map<string, string>();
    for (const s of slaves) {
      roleOf.set(s.id, s.role);
    }
    const pick = (role: 'worker' | 'monitor'): { ts: number[]; slices: BandwidthSlice[] } => {
      const buckets = new Map<number, Map<string, SampleRow>>();
      for (const s of rangeSamples) {
        const actualRole = roleOf.get(s.slave_id) ?? 'worker';
        if (role === 'monitor' ? actualRole !== 'monitor' : actualRole === 'monitor') {
          continue;
        }
        const t = Date.parse(s.ts);
        if (Number.isNaN(t)) {
          continue;
        }
        const bucket = Math.floor(t / 1000) * 1000;
        const bySlave = buckets.get(bucket) ?? new Map<string, SampleRow>();
        bySlave.set(s.slave_id, s);
        buckets.set(bucket, bySlave);
      }
      const observed = Array.from(buckets.keys()).sort((a, b) => a - b);
      // 与 buildReplay 一样补齐 1s 空桶：某个 slave 这一秒没有样本时沿用最近值，
      // 否则堆叠面积会出现规律性缺口，看起来像断线。
      const ts: number[] = [];
      if (observed.length > 0) {
        const start = observed[0];
        const end = observed[observed.length - 1];
        if ((end - start) / 1000 + 1 <= 20000) {
          for (let t = start; t <= end; t += 1000) {
            ts.push(t);
          }
        } else {
          ts.push(...observed);
        }
      }
      const ids = new Set<string>();
      for (const bySlave of buckets.values()) {
        for (const id of bySlave.keys()) {
          if (id) {
            ids.add(id);
          }
        }
      }
      const slices: BandwidthSlice[] = Array.from(ids).sort().map((id) => {
        let up = 0;
        let down = 0;
        const upValues: number[] = [];
        const downValues: number[] = [];
        for (const t of ts) {
          const row = buckets.get(t)?.get(id);
          if (row) {
            up = role === 'monitor' ? row.nic_tx_bps : row.upload_bps;
            down = role === 'monitor' ? row.nic_rx_bps : row.download_bps;
          }
          upValues.push(up);
          downValues.push(down);
        }
        return {
          id,
          label: slaveNameMap.get(id) ?? id,
          up: upValues,
          down: downValues,
        };
      });
      return { ts, slices };
    };
    return { worker: pick('worker'), monitor: pick('monitor') };
  }, [rangeSamples, slaves, slaveNameMap]);

  const replay = useMemo(() => {
    const roleOf = new Map<string, string>();
    for (const s of slaves) {
      roleOf.set(s.id, s.role);
    }
    // 采样点是「每个 slave 一条」，必须按时间戳分组做**跨 slave 聚合**：
    // 直接画会把单 slave 的配额当成总量（9 个 slave 各 10 → 显示 10 而非 90）。
    return buildReplay(rangeSamples, (slaveId) => roleOf.get(slaveId));
  }, [rangeSamples, slaves]);

  // 旧报告的单 slave 汇总行可能没有写 p50/p95/p99（历史 bug），
  // 用该 slave 最后一条采样点的分位兜底，避免整列显示 0。
  const sampleLatencyBySlave = useMemo(() => {
    const m = new Map<string, { p50: number; p95: number; p99: number }>();
    for (const s of rangeSamples) {
      if (!s.slave_id) {
        continue;
      }
      m.set(s.slave_id, { p50: s.p50_ms, p95: s.p95_ms, p99: s.p99_ms });
    }
    return m;
  }, [rangeSamples]);

  // 回放的监控侧数据转成 MonitorCharts 需要的形状。
  const replayMonitorSeries = useMemo<MonitorSeries>(() => {
    const m = replay.monitor;
    // 百分比类指标（CPU 构成、%util、await）跨节点取**均值**：
    // 求和会让多监控节点时出现 200% 这种没有物理意义的刻度；
    // 吞吐/字节类（磁盘读写、网卡、内存字节）仍是求和。
    const mean = (v: number, nodes: number) => (nodes > 0 ? v / nodes : 0);
    const baseLabel = (id: string) => slaveNameMap.get(id) ?? id;
    const labelCounts = new Map<string, number>();
    for (const n of replay.monitorNodes) {
      const base = baseLabel(n.id);
      labelCounts.set(base, (labelCounts.get(base) ?? 0) + 1);
    }
    const nodeSeries = (
      pick: (n: (typeof replay.monitorNodes)[number]) => number[],
    ) =>
      replay.monitorNodes.map((n) => {
        const base = baseLabel(n.id);
        return {
          id: n.id,
          label: (labelCounts.get(base) ?? 0) > 1 ? `${base} · ${n.id.slice(-6)}` : base,
          values: pick(n),
        };
      });
    return {
      ts: m.map((g) => g.ts),
      cpu: nodeSeries((n) => n.cpu),
      diskUtilByNode: nodeSeries((n) => n.diskUtil),
      diskReadByNode: nodeSeries((n) => n.diskRead),
      diskWriteByNode: nodeSeries((n) => n.diskWrite),
      diskAwaitByNode: nodeSeries((n) => n.diskAwait),
      netRxByNode: nodeSeries((n) => n.netRx),
      netTxByNode: nodeSeries((n) => n.netTx),
      netUtilByNode: nodeSeries((n) => n.netUtil),
      memPercentByNode: nodeSeries((n) => n.memPercent),
      cpuUser: m.map((g) => mean(g.cpuUser, g.nodes)),
      cpuSys: m.map((g) => mean(g.cpuSys, g.nodes)),
      cpuIowait: m.map((g) => mean(g.cpuIowait, g.nodes)),
      cpuIdle: m.map((g) => mean(g.cpuIdle, g.nodes)),
      memPercent: m.map((g) => (g.memTotal > 0 ? (g.memUsed / g.memTotal) * 100 : 0)),
      memUsed: m.map((g) => g.memUsed),
      memCache: m.map((g) => g.memCache),
      diskUtil: m.map((g) => mean(g.diskUtil, g.nodes)),
      diskRead: m.map((g) => g.diskRead),
      diskWrite: m.map((g) => g.diskWrite),
      diskAwait: m.map((g) => mean(g.diskAwait, g.nodes)),
      diskReadIops: m.map((g) => g.diskReadIops),
      diskWriteIops: m.map((g) => g.diskWriteIops),
      netRx: m.map((g) => g.netRx),
      netTx: m.map((g) => g.netTx),
      netUtil: m.map((g) => mean(g.netUtil, g.nodes)),
      netUtilByIface: Object.keys(
        m.reduce<Record<string, number>>((acc, g) => {
          for (const k of Object.keys(g.netUtilByIface)) {
            acc[k] = 0;
          }
          return acc;
        }, {}),
      ).map((iface) => ({
        iface,
        values: m.map((g) => mean(g.netUtilByIface[iface] ?? 0, g.nodes)),
      })),
      netRxByIface: Object.keys(
        m.reduce<Record<string, number>>((acc, g) => {
          for (const k of Object.keys(g.netRxByIface)) {
            acc[k] = 0;
          }
          return acc;
        }, {}),
      ).map((iface) => ({
        iface,
        values: m.map((g) => g.netRxByIface[iface] ?? 0),
      })),
      netTxByIface: Object.keys(
        m.reduce<Record<string, number>>((acc, g) => {
          for (const k of Object.keys(g.netTxByIface)) {
            acc[k] = 0;
          }
          return acc;
        }, {}),
      ).map((iface) => ({
        iface,
        values: m.map((g) => g.netTxByIface[iface] ?? 0),
      })),
    };
  }, [replay.monitor, replay.monitorNodes, slaveNameMap]);

  /** exportHtml 导出当前列表/详情为单页 HTML。 */
  const exportHtml = async () => {
    setExporting(true);
    setError('');
    setMessage('');
    try {
      await exportCurrentPage({
        filename: detail ? `LEAP-${detail.task.name || detail.task.id}` : 'LEAP-历史报告',
      });
      setMessage('已导出 HTML 报告');
    } catch (e) {
      setError(e instanceof Error ? e.message : '导出 HTML 报告失败');
    } finally {
      setExporting(false);
    }
  };

  /** actDelete 删除一份报告并刷新列表。 */
  const actDelete = async (targetId: string) => {
    setError('');
    setMessage('');
    try {
      await api.deleteTask(targetId);
      setSelected((prev) => {
        const next = new Set(prev);
        next.delete(targetId);
        return next;
      });
      setMessage('报告已删除');
      await reloadList();
      // 如果在详情页删除了当前报告，必须显式回到列表；列表页的删除按钮
      // 会 stopPropagation，不会再触发行点击跳详情。
      if (id === targetId) {
        navigate('/reports');
      }
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '删除失败');
    }
  };

  /** actBulkDelete 批量删除选中的报告；运行中的任务不可删除。 */
  const actBulkDelete = async () => {
    const ids = tasks
      .filter((t) => selected.has(t.id) && t.status !== 'running')
      .map((t) => t.id);
    if (ids.length === 0) {
      return;
    }
    if (!(await confirmDialog({ title: '确认删除', message: `确认删除选中的 ${ids.length} 份报告？\n采样点与汇总会一并删除，且不可恢复。`, confirmText: '删除', tone: 'danger' }))) {
      return;
    }
    setBulkBusy(true);
    setError('');
    setMessage('');
    let deleted = 0;
    let failed = 0;
    for (const taskId of ids) {
      try {
        await api.deleteTask(taskId);
        deleted += 1;
      } catch {
        failed += 1;
      }
    }
    setSelected(new Set());
    await reloadList();
    if (id && ids.includes(id)) {
      navigate('/reports');
    }
    if (failed > 0) {
      setError(`已删除 ${deleted} 份，${failed} 份删除失败`);
    } else {
      setMessage(`已删除 ${deleted} 份报告`);
    }
    setBulkBusy(false);
  };

  const selectableTasks = tasks.filter((t) => t.status !== 'running');
  const allSelected =
    selectableTasks.length > 0 && selectableTasks.every((t) => selected.has(t.id));
  const toggleSelected = (taskId: string, checked: boolean) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (checked) {
        next.add(taskId);
      } else {
        next.delete(taskId);
      }
      return next;
    });
  };

  const listColumns: Column<TaskRow>[] = [
    {
      key: 'select',
      title: (
        <input
          type="checkbox"
          aria-label="全选可删除报告"
          checked={allSelected}
          onChange={(e) => {
            setSelected(
              e.target.checked ? new Set(selectableTasks.map((t) => t.id)) : new Set(),
            );
          }}
          onClick={(e) => e.stopPropagation()}
        />
      ),
      width: '40px',
      render: (t) => (
        <input
          type="checkbox"
          aria-label={`选择报告 ${t.name || t.id}`}
          checked={selected.has(t.id)}
          disabled={t.status === 'running'}
          title={t.status === 'running' ? '运行中的任务请先停止' : '选择该报告'}
          onChange={(e) => toggleSelected(t.id, e.target.checked)}
          onClick={(e) => e.stopPropagation()}
        />
      ),
    },
    {
      key: 'name',
      title: '名称',
      sortValue: (t) => t.name,
      render: (t) => t.name || <span className="table__muted">（未命名）</span>,
    },
    { key: 'kind', title: '类型', sortValue: (t) => t.kind, render: (t) => taskKindLabel(t.kind) },
    {
      key: 'status',
      title: '状态',
      sortValue: (t) => t.status,
      render: (t) => (
        <StatusBadge
          tone={t.status === 'running' ? 'info' : t.status === 'stopped' ? 'ok' : t.status === 'failed' ? 'danger' : 'neutral'}
        >
          {t.status}
        </StatusBadge>
      ),
    },
    { key: 'conc', title: '目标并发', numeric: true, sortValue: (t) => t.target_concurrency, render: (t) => t.target_concurrency },
    { key: 'size', title: '文件大小', numeric: true, sortValue: (t) => t.file_size, render: (t) => (t.file_size ? formatBytes(t.file_size) : '—') },
    { key: 'created', title: '创建时间', sortValue: (t) => t.created_at, render: (t) => formatTime(t.created_at) },
    {
      key: 'ended',
      title: '结束时间',
      sortValue: (t) => t.ended_at ?? '',
      render: (t) => (t.ended_at ? formatTime(t.ended_at) : <span className="table__muted">—</span>),
    },
    {
      key: 'ops',
      title: '操作',
      render: (t) => (
        <div className="row row--tight">
          <button
            className="btn btn--secondary btn--sm"
            onClick={(e) => {
              e.stopPropagation();
              navigate(`/reports/${t.id}`);
            }}
          >
            详情
          </button>
          <button
            className="btn btn--danger btn--sm"
            disabled={t.status === 'running'}
            title={t.status === 'running' ? '运行中的任务请先停止' : '删除该报告及其采样数据'}
            onClick={async (e) => {
              e.stopPropagation();
              if (!(await confirmDialog({ title: '确认删除', message: `确认删除报告「${t.name || t.id}」？\n该任务的采样点与汇总会一并删除，且不可恢复。`, confirmText: '删除', tone: 'danger' }))) {
                return;
              }
              void actDelete(t.id);
            }}
          >
            删除
          </button>
        </div>
      ),
    },
  ];

  if (id) {
// live 段是否属于当前查看的任务。
  //
  // 后端的 `live` 是 **master 级聚合**（对所有 trusted slave 的最新计数求和），
  // 不是按任务过滤的 —— 正常情况下 master 同时只跑一个任务，所以两者等价。
  // 但如果出现「master 重启后残留旧任务记录」或将来支持多任务并行，
  // live 段就可能是**别的任务**的数据。所以这里用 task_id 严格比对，
  // 不匹配就不展示，避免把别的任务的计数挂到这个任务的报告上。
  const liveMatchesTask = !!detail?.live && detail.live.task_id === detail.task.id;

  return (
    <>
      <PageHeader
        title={detail ? detail.task.name || taskKindLabel(detail.task.kind) : '任务详情'}
        description={detail ? `${taskKindLabel(detail.task.kind)} · ${detail.task.id}` : undefined}
        actions={
          <div className="row row--tight">
            <button
              className="btn btn--secondary btn--sm"
              disabled={!detail || exporting}
              data-export-transient
              onClick={() => void exportHtml()}
            >
              {exporting ? '导出中…' : '导出 HTML'}
            </button>
            <a
              className="btn btn--secondary btn--sm"
              href={`/api/v1/tasks/${id}/requests?format=csv`}
              download
            >
              导出请求明细
            </a>
            <button className="btn btn--secondary btn--sm" onClick={() => navigate('/reports')}>
              返回列表
            </button>
          </div>
        }
      />

      {error ? <Notice tone="danger">{error}</Notice> : null}
      {message ? <Notice tone="ok">{message}</Notice> : null}
      {loading ? <Notice tone="info">加载中…</Notice> : null}

      {/* 任务还在跑：后端此时没有汇总，只给实时计数（live 段）。 */}
      {detail && !detail.summary && detail.live && liveMatchesTask ? (
          <Panel title="运行中" subtitle="任务尚未结束，这里是实时计数">
            <DescList
              items={[
                { label: '状态', value: detail.task.status },
                { label: '目标并发', value: detail.live.target_concurrency },
                { label: '实际并发', value: detail.live.actual_concurrency },
                { label: '尝试总数', value: formatNumber(detail.live.attempts_total) },
                {
                  label: '尝试失败数',
                  value: `${formatNumber(detail.live.attempts_failed)}（${(
                    (detail.live.attempts_failed / Math.max(detail.live.attempts_total, 1)) *
                    100
                  ).toFixed(2)}%）`,
                },
                { label: '完成成功数', value: formatNumber(detail.live.completed_ok) },
                { label: '上传带宽', value: formatRate(detail.live.upload_bps) },
                { label: '下载带宽', value: formatRate(detail.live.download_bps) },
                { label: 'p95', value: formatMs(detail.live.p95_ms) },
              ]}
            />
          </Panel>
        ) : null}

        {/* live 段与当前任务对不上：说明它属于另一个正在跑的任务，不能挂到这里。 */}
        {detail && !detail.summary && detail.live && !liveMatchesTask ? (
          <Notice tone="warn">
            该任务的实时计数暂不可用 —— master 当前汇报的是另一个任务（{detail.live.task_id}）的数据。
            任务结束后会生成汇总。
          </Notice>
        ) : null}

        {detail?.summary ? (
          <Panel title="汇总">
            <DescList
              items={[
                { label: '状态', value: detail.summary.status },
                { label: '持续时间', value: formatDuration(detail.summary.duration_sec) },
                { label: '目标并发', value: detail.summary.target_concurrency },
                { label: '峰值并发', value: detail.summary.peak_concurrency },
                { label: '尝试总数', value: formatNumber(detail.summary.attempts_total) },
                {
                  label: '尝试失败数',
                  value: `${formatNumber(detail.summary.attempts_failed)}（${(
                    (detail.summary.attempts_failed / Math.max(detail.summary.attempts_total, 1)) *
                    100
                  ).toFixed(2)}%）`,
                },
                { label: '完成成功数', value: formatNumber(detail.summary.completed_ok) },
                { label: '完成中止数', value: formatNumber(detail.summary.completed_aborted) },
                { label: '上传字节', value: formatBytes(detail.summary.bytes_uploaded) },
                { label: '下载字节', value: formatBytes(detail.summary.bytes_downloaded) },
                { label: '上传带宽', value: formatRate(detail.summary.upload_bps) },
                { label: '下载带宽', value: formatRate(detail.summary.download_bps) },
                { label: '总带宽', value: formatRate(detail.summary.total_bps) },
                { label: 'p50', value: formatMs(detail.summary.p50_ms) },
                { label: 'p95', value: formatMs(detail.summary.p95_ms) },
                { label: 'p99', value: formatMs(detail.summary.p99_ms) },
                { label: 'p99.9', value: formatMs(detail.summary.p999_ms) },
                { label: '最大', value: formatMs(detail.summary.max_ms) },
                { label: '已确认 slave', value: detail.summary.slaves_confirmed },
                { label: '超时 slave', value: detail.summary.slaves_timed_out },
              ]}
            />
            <div style={{ marginTop: 'var(--space-4)' }}>
              <div className="field__label">状态码分布</div>
              <div className="statuscodes">
                {Object.entries(detail.summary.status_codes ?? {}).length === 0 ? (
                  <span className="table__muted">—</span>
                ) : (
                  Object.entries(detail.summary.status_codes).map(([code, count]) => (
                    <span key={code} className="badge badge--neutral">
                      {code}: {formatNumber(count)}
                    </span>
                  ))
                )}
              </div>
            </div>
            <p className="field__hint" style={{ marginTop: 'var(--space-4)' }}>
              解读注意：并发为连续爬坡，报告中的「某并发下的响应时间」是瞬时采样，不是该并发持续运行的结果；
              立即重试策略下响应时间会失真，必须与失败率一起看。
            </p>
          </Panel>
        ) : null}

        {detail?.summary?.redirect && detail.summary.redirect.count > 0 ? (
          <Panel
            title="重定向跳"
            subtitle="独立统计：与整链延迟分开，仅计产生 302/301 等跳转请求"
          >
            <DescList
              items={[
                { label: '重定向跳数', value: formatNumber(detail.summary.redirect.count) },
                { label: 'p50', value: formatMs(detail.summary.redirect.p50_ms) },
                { label: 'p95', value: formatMs(detail.summary.redirect.p95_ms) },
                { label: 'p99', value: formatMs(detail.summary.redirect.p99_ms) },
                { label: 'p99.9', value: formatMs(detail.summary.redirect.p999_ms) },
                { label: '最大', value: formatMs(detail.summary.redirect.max_ms) },
              ]}
            />
            <p className="field__hint" style={{ marginTop: 'var(--space-3)' }}>
              主报告的 p50/p95/p99 是「整链端到端」（含 302 与最终文件传输）；
              这里的分位只反映跳转请求本身。对象存储重定向下载时，两者差异即定位开销。
            </p>
          </Panel>
        ) : null}

        {detail?.slaves && detail.slaves.length > 0 ? (
          <Panel title="各 slave 汇总" flush>
            <DataTable
              columns={[
                {
                  key: 'id',
                  title: '节点',
                  render: (s) => {
                    const name = slaveNameMap.get(s.slave_id) ?? s.slave_id;
                    return (
                      <div>
                        <div>{name}</div>
                        <div className="mono table__muted" style={{ fontSize: 'var(--text-xs)' }}>
                          {s.slave_id}
                        </div>
                      </div>
                    );
                  },
                },
                {
                  key: 'confirmed',
                  title: '已确认',
                  render: (s) => (s.confirmed ? '是' : <span className="table__muted">否</span>),
                },
                { key: 'attempts', title: '尝试', numeric: true, render: (s) => formatNumber(s.attempts_total) },
                { key: 'failed', title: '失败', numeric: true, render: (s) => formatNumber(s.attempts_failed) },
                { key: 'ok', title: '成功', numeric: true, render: (s) => formatNumber(s.completed_ok) },
                { key: 'up', title: '上传', numeric: true, render: (s) => formatBytes(s.bytes_uploaded) },
                { key: 'down', title: '下载', numeric: true, render: (s) => formatBytes(s.bytes_downloaded) },
                {
                  key: 'p50',
                  title: 'p50(ms)',
                  numeric: true,
                  render: (s) =>
                    (s.p50_ms || sampleLatencyBySlave.get(s.slave_id)?.p50 || 0).toFixed(1),
                },
                {
                  key: 'p95',
                  title: 'p95(ms)',
                  numeric: true,
                  render: (s) =>
                    (s.p95_ms || sampleLatencyBySlave.get(s.slave_id)?.p95 || 0).toFixed(1),
                },
                {
                  key: 'p99',
                  title: 'p99(ms)',
                  numeric: true,
                  render: (s) =>
                    (s.p99_ms || sampleLatencyBySlave.get(s.slave_id)?.p99 || 0).toFixed(1),
                },
                {
                  key: 'tps',
                  title: 'TPS',
                  numeric: true,
                  render: (s) =>
                    taskDuration > 0 ? (s.completed_ok / taskDuration).toFixed(1) : '—',
                },
                {
                  key: 'err',
                  title: '错误率',
                  numeric: true,
                  render: (s) =>
                    s.attempts_total > 0
                      ? `${((s.attempts_failed / s.attempts_total) * 100).toFixed(2)}%`
                      : '—',
                },
                {
                  key: 'codes',
                  title: '状态码',
                  render: (s) => <span className="table__muted">{formatStatusCodes(s.status_codes)}</span>,
                },
              ]}
              rows={detail.slaves}
              rowKey={(s) => s.slave_id}
            />
          </Panel>
        ) : null}

        <Panel title="时序回放" subtitle="1 秒时间桶；延迟使用全局合并分位（旧报告回落为各 slave 最大值）">
          {samples.length === 0 ? (
            <p className="field__hint">
              该任务没有采样点。后端按 10s 一批写入采样，采样点按 slave 分开落库。
            </p>
          ) : (
            <div className="stack">
              {replay.skipped > 0 ? (
                <Notice tone="info">
                  已跳过 {replay.skipped} 个无负载信号的采样点（老数据没有 slave_id，按启发式判定）。
                </Notice>
              ) : null}
              <div className="grid-2">
                <div>
                  <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
                    并发（聚合自全部压测节点）
                  </div>
                  <TimeSeries
                    theme={theme}
                    height={200}
                    xMin={axisMin}
                    xMax={axisMax}
                    series={[
                      {
                        id: 'r-target',
                        label: '目标并发',
                        dashed: true,
                        points: replay.worker.map((g) => ({ ts: g.ts, value: g.target })),
                      },
                      {
                        id: 'r-actual',
                        label: '实际并发',
                        area: true,
                        points: replay.worker.map((g) => ({ ts: g.ts, value: g.actual })),
                      },
                    ]}
                  />
                </div>
                <div>
                  <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
                    响应延迟分位（ms，聚合自全部压测节点）
                  </div>
                  <TimeSeries
                    theme={theme}
                    height={200}
                    unit="ms"
                    xMin={axisMin}
                    xMax={axisMax}
                    series={[
                      {
                        id: 'r-p50',
                        label: 'p50',
                        points: replay.worker.map((g) => ({
                          ts: g.ts,
                          value: g.globalP50 > 0 ? g.globalP50 : g.p50,
                        })),
                      },
                      {
                        id: 'r-p95',
                        label: 'p95',
                        points: replay.worker.map((g) => ({
                          ts: g.ts,
                          value: g.globalP95 > 0 ? g.globalP95 : g.p95,
                        })),
                      },
                      {
                        id: 'r-p99',
                        label: 'p99',
                        points: replay.worker.map((g) => ({
                          ts: g.ts,
                          value: g.globalP99 > 0 ? g.globalP99 : g.p99,
                        })),
                      },
                    ]}
                  />
                </div>
              </div>
              <div>
                <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
                  TPS（每秒完成成功数，左轴） / 失败率（右轴）
                </div>
                <TimeSeries
                  theme={theme}
                  height={200}
                  rightUnit="%"
                      xMin={axisMin}
                  xMax={axisMax}
                  series={[
                    {
                      id: 'r-tps',
                      label: 'TPS',
                      area: true,
                      points: replay.worker.map((g) => ({ ts: g.ts, value: g.tps })),
                    },
                    {
                      id: 'r-failure-rate',
                      label: '失败率',
                      color: theme.danger,
                      unit: '%',
                      axis: 'right',
                      points: replay.worker.map((g) => ({ ts: g.ts, value: g.failureRate })),
                    },
                  ]}
                />
              </div>
              <div>
                <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
                  压测带宽（bit/s，按 worker 堆叠，上传为正 / 下载为负）
                </div>
                <BandwidthStack
                  ts={historicalBandwidth.worker.ts}
                  slices={historicalBandwidth.worker.slices}
                  theme={theme}
                  height={200}
                  xMin={axisMin}
                  xMax={axisMax}
                />
              </div>
              {historicalBandwidth.monitor.slices.length > 0 ? (
                <div>
                  <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
                    监控节点网卡带宽（bit/s，按 monitor 堆叠，TX 为正 / RX 为负）
                  </div>
                  <BandwidthStack
                    ts={historicalBandwidth.monitor.ts}
                    slices={historicalBandwidth.monitor.slices}
                    theme={theme}
                    height={200}
                    xMin={axisMin}
                    xMax={axisMax}
                  />
                </div>
              ) : null}
              {replay.monitor.length > 0 ? (
                <div>
                  <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
                    监控节点资源（聚合自 monitor 节点）
                  </div>
                  <MonitorCharts data={replayMonitorSeries} theme={theme} compact />
                </div>
              ) : null}
            </div>
          )}
        </Panel>

      </>
    );
  }

  return (
    <>
      <PageHeader
        title="历史报告"
        actions={
          <div className="row row--tight">
            <button
              className="btn btn--secondary btn--sm"
              disabled={loading || exporting}
              data-export-transient
              onClick={() => void exportHtml()}
            >
              {exporting ? '导出中…' : '导出 HTML'}
            </button>
            <button
              className="btn btn--danger btn--sm"
              disabled={selected.size === 0 || bulkBusy}
              onClick={() => void actBulkDelete()}
            >
              {bulkBusy ? '删除中…' : `批量删除${selected.size > 0 ? `（${selected.size}）` : ''}`}
            </button>
            <button className="btn btn--secondary btn--sm" onClick={() => void reloadList()}>
              刷新
            </button>
          </div>
        }
      />

      {error ? <Notice tone="danger">{error}</Notice> : null}

      <Panel title="任务列表" flush>
        <DataTable
          columns={listColumns}
          rows={tasks}
          rowKey={(t) => t.id}
          onRowClick={(t) => navigate(`/reports/${t.id}`)}
          empty="还没有任何任务记录。"
        />
      </Panel>
    </>
  );
}
