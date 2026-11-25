/**
 * TopDestinations 展示「流量最高的目标 host」。
 *
 * 数据来自压测执行器的按请求目标统计，不是内核网卡接口流量：
 * 下载经 302 跳到对象存储时，会归到对象存储的域名/IP，更接近 iftop 的观察方式。
 */
import { DestinationStat } from '../api/client';
import { formatBytes, formatNumber } from '../lib/format';
import { Panel } from './ui';

/** TopDestinationsProps 是组件属性。 */
export interface TopDestinationsProps {
  items: DestinationStat[];
  /** 最多展示条数，默认 20。 */
  limit?: number;
}

/** TopDestinations 渲染目标流量 Top 表。 */
export function TopDestinations(props: TopDestinationsProps): JSX.Element {
  const limit = props.limit ?? 20;
  const items = [...props.items]
    .sort((a, b) => b.tx_bytes + b.rx_bytes - (a.tx_bytes + a.rx_bytes))
    .slice(0, limit);
  const total = items.reduce((sum, d) => sum + d.tx_bytes + d.rx_bytes, 0);

  return (
    <Panel
      title="目标流量 Top"
      subtitle="按请求目标 host 累计，类似 iftop；下载重定向会归到最终对象存储域名"
      flush
    >
      {items.length === 0 ? (
        <p className="table__muted" style={{ padding: 'var(--space-4)' }}>
          暂无目标流量数据（任务开始并产生请求后出现）。
        </p>
      ) : (
        <table className="table">
          <thead>
            <tr>
              <th>目标</th>
              <th>IP</th>
              <th className="num">请求</th>
              <th className="num">上传</th>
              <th className="num">下载</th>
              <th className="num">合计</th>
              <th className="num">占比</th>
            </tr>
          </thead>
          <tbody>
            {items.map((d) => {
              const bytes = d.tx_bytes + d.rx_bytes;
              return (
                <tr key={`${d.host}-${d.ip ?? ''}`}>
                  <td className="mono">{d.host}</td>
                  <td className="mono table__muted">{d.ip || '—'}</td>
                  <td className="num">{formatNumber(d.requests)}</td>
                  <td className="num">{formatBytes(d.tx_bytes)}</td>
                  <td className="num">{formatBytes(d.rx_bytes)}</td>
                  <td className="num">{formatBytes(bytes)}</td>
                  <td className="num">{total > 0 ? `${((bytes / total) * 100).toFixed(1)}%` : '—'}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
    </Panel>
  );
}
