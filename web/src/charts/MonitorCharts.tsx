/**
 * 监控图表组：把「monitor 节点侧的 OS 指标」渲染成一组标准图表。
 *
 * 三个页面（总览 / 并发压测 / 历史报告回放）都需要这组图，
 * 抽成组件保证它们的口径与样式完全一致。
 *
 * 图表清单（全部聚合自 monitor 节点）：
 *   1. CPU 利用率（按节点分组）+ user/sys/iowait/idle 分项构成；
 *   2. 内存利用率（已用占比 + 缓存量）；
 *   3. 磁盘 IO 利用率（%util + 平均等待）；
 *   4. 磁盘读写速度；
 *   5. 网卡利用率（%，按节点，(RX+TX)/链路速率）；
 *   6. 网络流向（按接口的 rx/tx，类似 iftop）。
 */
import { useMemo } from 'react';

import { TimeSeries } from './TimeSeries';
import { MonitorSeries } from '../lib/series';
import { ChartTheme } from '../theme/echarts';
import { formatBytes } from '../lib/format';

/** MonitorChartsProps 是监控图表组属性。 */
export interface MonitorChartsProps {
  /** monitor 指标的时序数据。 */
  data: MonitorSeries;
  /** 主题配色。 */
  theme: ChartTheme;
  /** 是否显示紧凑模式（历史报告回放用较小高度）。 */
  compact?: boolean;
}

/** MonitorCharts 渲染 monitor 侧的 OS 指标图表组。 */
export function MonitorCharts(props: MonitorChartsProps): JSX.Element {
  const { data, theme, compact } = props;
  const h = compact ? 180 : 220;

  // 网卡利用率：只有一个接口时直接显示该接口；多接口时额外给一条「合计」。
  // 利用率是百分比，不能像流量那样跨接口求和。
  const utilSeries = useMemo(() => {
    const nodes =
      data.netUtilByNode.length > 0
        ? data.netUtilByNode
        : data.netUtilByIface.map((x) => ({ id: `iface-${x.iface}`, label: x.iface, values: x.values }));
    if (nodes.length > 0) {
      return nodes.map((item) => ({
        id: `net-util-${item.id}`,
        label: item.label,
        points: data.ts.map((t, i) => ({ ts: t, value: item.values[i] ?? 0 })),
      }));
    }
    return [
      {
        id: 'net-util-all',
        label: '合计',
        points: data.ts.map((t, i) => ({ ts: t, value: data.netUtil[i] ?? 0 })),
      },
    ];
  }, [data.netUtil, data.netUtilByNode, data.netUtilByIface, data.ts]);

  if (data.ts.length === 0) {
    return (
      <div className="table__muted" style={{ padding: 'var(--space-4)' }}>
        暂无监控节点数据 —— 需要至少一个 monitor 角色的节点接入（只采集 OS 指标，不参与压测）。
      </div>
    );
  }

  return (
    <>
      <div className="grid-2">
        <div>
          <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
            CPU 利用率（%，按节点）
          </div>
          <TimeSeries
            theme={theme}
            height={h}
            unit="%"
            series={data.cpu.map((c) => ({
              id: `cpu-${c.id}`,
              label: c.label,
              points: data.ts.map((t, i) => ({ ts: t, value: c.values[i] ?? 0 })),
            }))}
          />
        </div>
        <div>
          <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
            CPU 构成（%，user / sys / iowait / idle，多节点取均值）
          </div>
          <TimeSeries
            theme={theme}
            height={h}
            unit="%"
            series={[
              {
                id: 'cpu-user',
                label: 'user',
                points: data.ts.map((t, i) => ({ ts: t, value: data.cpuUser[i] ?? 0 })),
              },
              {
                id: 'cpu-sys',
                label: 'sys',
                points: data.ts.map((t, i) => ({ ts: t, value: data.cpuSys[i] ?? 0 })),
              },
              {
                id: 'cpu-iowait',
                label: 'iowait',
                points: data.ts.map((t, i) => ({ ts: t, value: data.cpuIowait[i] ?? 0 })),
              },
              {
                id: 'cpu-idle',
                label: 'idle',
                points: data.ts.map((t, i) => ({ ts: t, value: data.cpuIdle[i] ?? 0 })),
              },
            ]}
          />
        </div>
      </div>

      <div className="grid-2">
        <div>
          <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
            内存利用率（%，已用占比）
          </div>
          <TimeSeries
            theme={theme}
            height={h}
            unit="%"
            series={[
              {
                id: 'mem-pct',
                label: '已用占比',
                area: true,
                points: data.ts.map((t, i) => ({ ts: t, value: data.memPercent[i] ?? 0 })),
              },
            ]}
          />
          <div className="field__hint" style={{ marginTop: 'var(--space-2)' }}>
            已用 {formatBytes(data.memUsed[data.memUsed.length - 1] ?? 0)} · 缓存{' '}
            {formatBytes(data.memCache[data.memCache.length - 1] ?? 0)}
          </div>
        </div>
        <div>
          <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
            磁盘 IO 利用率（%util，按节点）与平均等待（ms）
          </div>
          <TimeSeries
            theme={theme}
            height={h}
            unit="%"
            series={
              data.diskUtilByNode.length > 0
                ? data.diskUtilByNode.map((n) => ({
                    id: `disk-util-${n.id}`,
                    label: n.label,
                    points: data.ts.map((t, i) => ({ ts: t, value: n.values[i] ?? 0 })),
                  }))
                : [
                    {
                      id: 'disk-util',
                      label: '%util',
                      area: true,
                      points: data.ts.map((t, i) => ({ ts: t, value: data.diskUtil[i] ?? 0 })),
                    },
                  ]
            }
          />
          <div className="field__hint" style={{ marginTop: 'var(--space-2)' }}>
            平均等待 {(data.diskAwait[data.diskAwait.length - 1] ?? 0).toFixed(2)} ms
          </div>
        </div>
      </div>

      <div className="grid-2">
        <div>
          <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
            磁盘读写速度（bit/s，按节点）与 IOPS（次/秒，合计）
          </div>
          <TimeSeries
            theme={theme}
            height={h}
            series={
              data.diskReadByNode.length > 0
                ? [
                    ...data.diskReadByNode.map((n) => ({
                      id: `disk-read-${n.id}`,
                      label: `读 ${n.label}`,
                      area: true,
                      points: data.ts.map((t, i) => ({ ts: t, value: n.values[i] ?? 0 })),
                    })),
                    ...data.diskWriteByNode.map((n) => ({
                      id: `disk-write-${n.id}`,
                      label: `写 ${n.label}`,
                      area: true,
                      points: data.ts.map((t, i) => ({ ts: t, value: n.values[i] ?? 0 })),
                    })),
                    {
                      id: 'disk-read-iops',
                      label: '读 IOPS（合计）',
                      dashed: true,
                      points: data.ts.map((t, i) => ({ ts: t, value: data.diskReadIops[i] ?? 0 })),
                    },
                    {
                      id: 'disk-write-iops',
                      label: '写 IOPS（合计）',
                      dashed: true,
                      points: data.ts.map((t, i) => ({ ts: t, value: data.diskWriteIops[i] ?? 0 })),
                    },
                  ]
                : [
                    {
                      id: 'disk-read',
                      label: '读速率',
                      area: true,
                      points: data.ts.map((t, i) => ({ ts: t, value: data.diskRead[i] ?? 0 })),
                    },
                    {
                      id: 'disk-write',
                      label: '写速率',
                      area: true,
                      points: data.ts.map((t, i) => ({ ts: t, value: data.diskWrite[i] ?? 0 })),
                    },
                    {
                      id: 'disk-read-iops',
                      label: '读 IOPS',
                      dashed: true,
                      points: data.ts.map((t, i) => ({ ts: t, value: data.diskReadIops[i] ?? 0 })),
                    },
                    {
                      id: 'disk-write-iops',
                      label: '写 IOPS',
                      dashed: true,
                      points: data.ts.map((t, i) => ({ ts: t, value: data.diskWriteIops[i] ?? 0 })),
                    },
                  ]
            }
          />
          <div className="field__hint" style={{ marginTop: 'var(--space-2)' }}>
            IOPS：读 {(data.diskReadIops[data.diskReadIops.length - 1] ?? 0).toFixed(0)} / 写{' '}
            {(data.diskWriteIops[data.diskWriteIops.length - 1] ?? 0).toFixed(0)} 次/秒
          </div>
        </div>
        <div>
          <div className="field__label" style={{ marginBottom: 'var(--space-2)' }}>
            网卡利用率（%，按节点，(RX+TX)/链路速率）
          </div>
          <TimeSeries theme={theme} height={h} unit="%" series={utilSeries} />
          <div className="field__hint" style={{ marginTop: 'var(--space-2)' }}>
            链路速率读自 /sys/class/net/&lt;iface&gt;/speed；bond 接口回退为各 slave 速率之和。
          </div>
        </div>
      </div>
    </>
  );
}
