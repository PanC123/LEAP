/**
 * MonitorFlowTop 展示 monitor 节点上的连接方向流量 Top。
 *
 * 与 slave 侧「应用请求目标」不同：数据来自 monitor 主机的 TCP 连接计数，
 * 明确区分 inbound/outbound 与来源/目标地址，接近 iftop 的观察方式。
 */
import { SocketFlow } from '../api/client';
import { formatBytes, formatRate } from '../lib/format';
import { Panel } from './ui';

/** MonitorFlowTopProps 是组件属性。 */
export interface MonitorFlowTopProps {
  items: SocketFlow[];
  /** 最多展示条数，默认 30。 */
  limit?: number;
}

/** MIN_FLOW_BPS 是展示阈值：1 MB/s（字节口径）换算为 bit/s。 */
const MIN_FLOW_BPS = 8_000_000;

/**
 * isIPv6Address 判断 ss 输出的地址是否属于 IPv6。
 *
 * ss 的 IPv6 地址形如 `[2408:...]:443` 或 `::1:443`；IPv4 只有一个冒号（端口），
 * 因此「带方括号」或「冒号数量 > 1」即可判定为 IPv6。
 */
function isIPv6Address(addr: string): boolean {
  return addr.startsWith('[') || (addr.match(/:/g)?.length ?? 0) > 1;
}

/** MonitorFlowTop 渲染 monitor 连接流量 Top 表。 */
export function MonitorFlowTop(props: MonitorFlowTopProps): JSX.Element {
  const items = [...props.items]
    .filter(
      (f) =>
        f.bps >= MIN_FLOW_BPS &&
        !isIPv6Address(f.source) &&
        !isIPv6Address(f.destination),
    )
    .sort((a, b) => b.bps - a.bps)
    .slice(0, props.limit ?? 30);

  return (
    <Panel
      title="监控节点流量 Top"
      subtitle="monitor 主机 TCP 连接，仅显示 ≥1 MB/s 且排除 IPv6；按最近采样速率排序"
      flush
    >
      {items.length === 0 ? (
        <p className="table__muted" style={{ padding: 'var(--space-4)' }}>
          暂无 ≥1 MB/s 的 IPv4 monitor 连接流量（需要 monitor 节点运行在 Linux 且可执行 ss）。
        </p>
      ) : (
        <table className="table">
          <thead>
            <tr>
              <th>方向</th>
              <th>来源</th>
              <th>目标</th>
              <th className="num">当前速率</th>
              <th className="num">累计</th>
            </tr>
          </thead>
          <tbody>
            {items.map((f) => (
              <tr key={`${f.direction}-${f.source}-${f.destination}`}>
                <td>
                  <span className={`badge badge--${f.direction === 'inbound' ? 'ok' : 'info'}`}>
                    {f.direction === 'inbound' ? '入站' : '出站'}
                  </span>
                </td>
                <td className="mono">{f.source}</td>
                <td className="mono">{f.destination}</td>
                <td className="num">{formatRate(f.bps)}</td>
                <td className="num">{formatBytes(f.bytes)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Panel>
  );
}
