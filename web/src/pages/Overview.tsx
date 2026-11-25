/**
 * 总览页：运维控制台的「一屏视图」。
 *
 * 信息层次（自上而下）：
 *   1. **状态条** —— 当前任务、并发、吞吐、失败率、延迟：一排指标块回答「现在正常吗」；
 *   2. **带宽双向堆积图** —— 上传/下载的净带宽随时间变化，0 轴居中，slave 构成可见；
 *   3. **并发两线 + 延迟三线** —— 目标/实际的落差说明瓶颈在哪；
 *   4. **slave 明细表 + monitor 资源图表** —— 谁在干活、资源是否打满。
 */
import { useMemo } from 'react';

import { BandwidthStack } from '../charts/BandwidthStack';
import { MonitorCharts } from '../charts/MonitorCharts';
import { TimeSeries } from '../charts/TimeSeries';
import { Column, DataTable, isMonitor, MetricCard, Notice, PageHeader, Panel, StatusBadge } from '../components/ui';
import { MonitorFlowTop } from '../components/MonitorFlowTop';
import { Slave } from '../api/client';
import { failRatio, formatBytes, formatMs, formatNumber, formatRate } from '../lib/format';
import { slaveDisplayName } from '../lib/names';
import {
  buildConcurrencySeries,
  buildLatencySeries,
  buildMonitorSeries,
  buildSliceSeries,
  filterSlices,
  trimFrames,
} from '../lib/series';
import { useChartTheme } from '../state/theme';
import { useLiveFrames, useLiveMeta } from '../state/live';

/** Overview 是总览页。 */
export default function Overview(): JSX.Element {
  const theme = useChartTheme();
  const frames = useLiveFrames();
  const meta = useLiveMeta();

  const windowed = useMemo(() => trimFrames(frames), [frames]);
  const last = windowed.length > 0 ? windowed[windowed.length - 1] : null;

  const sliceData = useMemo(() => buildSliceSeries(windowed), [windowed]);
  const conc = useMemo(() => buildConcurrencySeries(windowed), [windowed]);
  const lat = useMemo(() => buildLatencySeries(windowed), [windowed]);
  const monitor = useMemo(() => buildMonitorSeries(windowed), [windowed]);
  // 带宽图按角色分离：worker 看压测流量，monitor 看网卡流量。
  const workerSlices = useMemo(() => filterSlices(sliceData.slices, 'worker'), [sliceData.slices]);
  const monitorSlices = useMemo(() => filterSlices(sliceData.slices, 'monitor'), [sliceData.slices]);

  // slave 明细：优先用 slaves 事件（含 pending/revoked），没有则退回快照里的。
  const slaves: Slave[] = meta.slaves.length > 0 ? meta.slaves : (meta.snapshot?.slaves ?? []);

  const failRate = last ? failRatio(last.attemptsFailed, last.attemptsTotal) : 0;

  // 监控节点（monitor）只采集 OS 指标，不参与压测：
  // 没有并发数、吞吐量、延迟。把它和压测节点分表展示，
  // 避免把「两类不同的东西」混在一张表里，也避免显示 0 造成误读。
  const workers = slaves.filter((s) => !isMonitor(s));
  const monitors = slaves.filter((s) => isMonitor(s));

  const workerColumns: Column<Slave>[] = [
    {
      key: 'id',
      title: '节点',
      sortValue: (s) => slaveDisplayName(s),
      render: (s) => (
        <div>
          <div>{slaveDisplayName(s)}</div>
          <div className="mono table__muted" style={{ fontSize: 'var(--text-xs)' }}>
            {s.id}
          </div>
        </div>
      ),
    },
    {
      key: 'host',
      title: '主机',
      render: (s) => s.hostname || s.label || '—',
    },
    {
      key: 'state',
      title: '状态',
      render: (s) => (
        <StatusBadge tone={s.state === 'trusted' ? 'ok' : s.state === 'revoked' ? 'danger' : 'warn'}>
          {s.state}
        </StatusBadge>
      ),
    },
    {
      key: 'online',
      title: '在线',
      render: (s) => (s.online ? <span className="num">是</span> : <span className="table__muted">否</span>),
    },
    {
      key: 'quota',
      title: '配额',
      numeric: true,
      render: (s) => s.quota,
    },
    {
      key: 'actual',
      title: '实际并发',
      numeric: true,
      render: (s) => s.actual,
    },
    {
      key: 'limit',
      title: '受限原因',
      render: (s) => s.limit_reason || <span className="table__muted">—</span>,
    },
    {
      key: 'up',
      title: '上传',
      numeric: true,
      render: (s) => formatRate(s.bandwidth.upload_bps),
    },
    {
      key: 'down',
      title: '下载',
      numeric: true,
      render: (s) => formatRate(s.bandwidth.download_bps),
    },
    {
      key: 'cpu',
      title: 'CPU',
      numeric: true,
      render: (s) => `${s.os.cpu_percent.toFixed(1)}%`,
    },
    {
      key: 'mem',
      title: '内存',
      numeric: true,
      render: (s) => formatBytes(s.os.mem_used_bytes),
    },
    {
      key: 'p99',
      title: 'p99(ms)',
      numeric: true,
      render: (s) => s.latency.p99_ms.toFixed(1),
    },
  ];

  // 监控节点的列：只有 OS 侧指标 —— 没有并发、吞吐、延迟。
  const monitorColumns: Column<Slave>[] = [
    {
      key: 'id',
      title: '节点',
      sortValue: (s) => slaveDisplayName(s),
      render: (s) => (
        <div>
          <div>{slaveDisplayName(s)}</div>
          <div className="mono table__muted" style={{ fontSize: 'var(--text-xs)' }}>
            {s.id}
          </div>
        </div>
      ),
    },
    {
      key: 'host',
      title: '主机',
      render: (s) => s.hostname || s.label || '—',
    },
    {
      key: 'state',
      title: '状态',
      render: (s) => (
        <StatusBadge tone={s.state === 'trusted' ? 'ok' : s.state === 'revoked' ? 'danger' : 'warn'}>
          {s.state}
        </StatusBadge>
      ),
    },
    {
      key: 'online',
      title: '在线',
      render: (s) => (s.online ? <span className="num">是</span> : <span className="table__muted">否</span>),
    },
    {
      key: 'cpu',
      title: 'CPU',
      numeric: true,
      render: (s) => `${s.os.cpu_percent.toFixed(1)}%`,
    },
    {
      key: 'mem',
      title: '内存',
      numeric: true,
      render: (s) => formatBytes(s.os.mem_used_bytes),
    },
    {
      key: 'disk',
      title: '磁盘读/写',
      numeric: true,
      render: (s) => (
        <div>
          <div className="num">{formatRate(s.os.disk_read_bps)}</div>
          <div className="num table__muted">{formatRate(s.os.disk_write_bps)}</div>
        </div>
      ),
    },
    {
      key: 'net',
      title: '网卡收/发',
      numeric: true,
      render: (s) => (
        <div>
          <div className="num">{formatRate(s.os.net_rx_bps)}</div>
          <div className="num table__muted">{formatRate(s.os.net_tx_bps)}</div>
        </div>
      ),
    },
  ];

  return (
    <>
      <PageHeader title="总览" />

      {!meta.snapshot ? (
        <Notice tone="info">正在等待 master 的第一帧指标快照…</Notice>
      ) : null}

      <div className="metric-grid">
        <MetricCard
          label="实际并发"
          value={last ? last.actual : '—'}
          tone="accent"
          accent
          hint={last ? `目标 ${last.target}` : '等待数据'}
        />
        <MetricCard
          label="上传带宽"
          value={last ? formatRate(last.uploadBps) : '—'}
          tone="upload"
          hint="净上传（流向 Artifactory）"
        />
        <MetricCard
          label="下载带宽"
          value={last ? formatRate(last.downloadBps) : '—'}
          tone="download"
          hint="净下载（离开 Artifactory）"
        />
        <MetricCard
          label="p95 延迟"
          value={last ? formatMs(last.p95) : '—'}
          hint={last ? `p50 ${formatMs(last.p50)} · p99 ${formatMs(last.p99)}` : '等待数据'}
        />
        <MetricCard
          label="失败率"
          value={last ? `${(failRate * 100).toFixed(2)}%` : '—'}
          tone={failRate > 0.05 ? 'danger' : failRate > 0 ? 'warn' : 'ok'}
          hint={
            last
              ? `失败 ${formatNumber(last.attemptsFailed)} / 尝试 ${formatNumber(last.attemptsTotal)}`
              : '等待数据'
          }
        />
        <MetricCard
          label="完成请求"
          value={last ? formatNumber(last.completedOk) : '—'}
          hint={last ? `已尝试 ${formatNumber(last.attemptsTotal)}` : '等待数据'}
        />
      </div>

      <Panel
        title="压测带宽（上传为正、下载为负，0 轴居中）"
        subtitle="聚合自压测节点（worker）：同方向内按节点堆叠"
      >
        <BandwidthStack ts={sliceData.ts} slices={workerSlices} theme={theme} height={260} />
      </Panel>

      <Panel
        title="监控节点网卡带宽"
        subtitle="聚合自监控节点（monitor）：网卡收发流量（上方为发送、下方为接收），与压测流量无关"
      >
        <BandwidthStack
          ts={sliceData.ts}
          slices={monitorSlices.map((s) => ({
            ...s,
            up: s.up,
            down: s.down,
          }))}
          theme={theme}
          height={260}
        />
      </Panel>

      <div className="grid-2">
        <Panel title="并发" subtitle="目标 / 实际（聚合自全部压测节点）">
          <TimeSeries
            theme={theme}
            height={240}
            series={[
              {
                id: 'conc-target',
                label: '目标并发',
                dashed: true,
                points: conc.ts.map((t, i) => ({ ts: t, value: conc.target[i] })),
              },
              {
                id: 'conc-actual',
                label: '实际并发',
                area: true,
                points: conc.ts.map((t, i) => ({ ts: t, value: conc.actual[i] })),
              },
            ]}
          />
        </Panel>

        <Panel title="响应延迟分位" subtitle="所有 slave 的请求合并后计算">
          <TimeSeries
            theme={theme}
            height={240}
            unit="ms"
            logScale
            series={[
              {
                id: 'lat-p50',
                label: 'p50',
                points: lat.ts.map((t, i) => ({ ts: t, value: lat.p50[i] })),
              },
              {
                id: 'lat-p95',
                label: 'p95',
                points: lat.ts.map((t, i) => ({ ts: t, value: lat.p95[i] })),
              },
              {
                id: 'lat-p99',
                label: 'p99',
                points: lat.ts.map((t, i) => ({ ts: t, value: lat.p99[i] })),
              },
            ]}
          />
        </Panel>
      </div>

      <Panel title="监控节点资源" subtitle="以下指标全部聚合自 monitor 节点">
        <MonitorCharts data={monitor} theme={theme} />
      </Panel>

      <MonitorFlowTop items={meta.snapshot?.monitor_flows ?? []} />

      <Panel
        title="压测节点明细"
        subtitle="受限原因反映 slave 侧的磁盘/带宽约束"
        flush
      >
        <DataTable
          columns={workerColumns}
          rows={workers}
          rowKey={(s) => s.id}
          empty="暂无压测节点接入。slave 启动后需在「Slave 管理」页确认信任。"
        />
      </Panel>

      {monitors.length > 0 ? (
        <Panel
          title="监控节点"
          subtitle="只采集 OS 指标，不参与压测、不分配配额 —— 通常装在 Artifactory 所在机器上"
          flush
        >
          <DataTable columns={monitorColumns} rows={monitors} rowKey={(s) => s.id} />
        </Panel>
      ) : null}
    </>
  );
}
