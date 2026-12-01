/**
 * slave 管理页：信任 / 吊销 / 权重 / 带宽上限 / 磁盘水位。
 *
 * 表格数据来自 SSE 的 slaves 事件（含 pending / revoked），
 * 操作后立即重新拉取，避免与推送存在短暂不一致。
 */
import { useCallback, useEffect, useState } from 'react';

import { api, ApiError, Slave } from '../api/client';
import {
  Column,
  DataTable,
  isMonitor,
  Notice,
  PageHeader,
  Panel,
  RoleBadge,
  StatusBadge,
} from '../components/ui';
import { formatBits, formatBytes, formatRate, formatRelative } from '../lib/format';
import { slaveDisplayName } from '../lib/names';
import { useLiveMeta } from '../state/live';
import { confirmDialog } from '../lib/confirm';
import { useAutoDismiss } from '../lib/useAutoDismiss';

/**
 * dash 是「该指标对这个节点不适用」时的占位。
 *
 * 刻意不用 0：0 会被读成「有数据但恰好是 0」。
 */
const dash = <span className="table__muted">—</span>;

/** Slaves 是 slave 管理页。 */
export default function Slaves(): JSX.Element {
  const meta = useLiveMeta();
  const [slaves, setSlaves] = useState<Slave[]>([]);
  const [error, setError] = useState('');
  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);

  const reload = useCallback(async () => {
    try {
      const rows = await api.slaves();
      setSlaves(rows);
      setError('');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '加载 slave 列表失败');
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  // SSE 推送到达时同步刷新（状态、在线、实际并发等是实时字段）。
  useEffect(() => {
    if (meta.slaves.length > 0) {
      setSlaves(meta.slaves);
    }
  }, [meta.slaves]);

  const act = async (fn: () => Promise<unknown>, ok?: string) => {
    setError('');
    setMessage('');
    try {
      await fn();
      await reload();
      if (ok) {
        setMessage(ok);
      }
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '操作失败');
    }
  };

  /** purgeOne 删除单个已吊销节点（状态列与操作列共用）。 */
  const purgeOne = async (s: Slave) => {
    if (!(await confirmDialog({ title: '确认删除', message: `确认删除已吊销的 slave「${slaveDisplayName(s)}」？`, confirmText: '删除', tone: 'danger' }))) {
      return;
    }
    void act(() => api.purgeSlave(s.id), '已删除该 slave');
  };

  const columns: Column<Slave>[] = [
    {
      key: 'name',
      title: '名称',
      sortValue: (s) => slaveDisplayName(s),
      render: (s) => (
        <div>
          {/* 名称可直接编辑：失焦即保存。图表图例显示的就是这个名字。 */}
          <input
            type="text"
            defaultValue={s.name ?? ''}
            placeholder={s.hostname || s.label || s.id}
            style={{ width: 160 }}
            title="自定义名称（图表图例显示；留空则用主机名）"
            onBlur={(e) => {
              const v = e.target.value.trim();
              if (v !== (s.name ?? '')) {
                void act(() => api.setSlaveName(s.id, v), '名称已更新');
              }
            }}
          />
          <div className="table__muted mono" style={{ fontSize: 'var(--text-xs)' }}>
            {s.id}
          </div>
        </div>
      ),
    },
    {
      key: 'role',
      title: '角色',
      sortValue: (s) => s.role,
      render: (s) => <RoleBadge role={s.role} />,
    },
    {
      key: 'version',
      title: '版本',
      render: (s) => <span className="mono table__muted">{s.agent_version || '—'}</span>,
    },
    {
      key: 'state',
      title: '状态',
      sortValue: (s) => s.state,
      render: (s) => (
        <div className="row row--tight">
          <StatusBadge tone={s.state === 'trusted' ? 'ok' : s.state === 'revoked' ? 'danger' : 'warn'}>
            {s.state}
          </StatusBadge>
          {s.state === 'revoked' ? (
            <button className="btn btn--ghost btn--sm" onClick={() => purgeOne(s)}>
              删除
            </button>
          ) : null}
        </div>
      ),
    },
    {
      key: 'online',
      title: '在线',
      sortValue: (s) => (s.online ? 1 : 0),
      render: (s) =>
        s.online ? (
          <span className="num">是</span>
        ) : (
          <span className="table__muted" title={formatRelative(s.last_seen)}>
            否（{formatRelative(s.last_seen)}）
          </span>
        ),
    },
    {
      key: 'weight',
      title: '权重',
      numeric: true,
      sortValue: (s) => s.weight,
      render: (s) =>
        isMonitor(s) ? (
          // monitor 节点不参与配额分配，权重对它无意义。
          <span className="table__muted" title="监控节点不参与配额分配">
            —
          </span>
        ) : (
          <input
            type="number"
            min={0}
            defaultValue={s.weight}
            style={{ width: 72 }}
            onBlur={(e) => act(() => api.setWeight(s.id, Number(e.target.value)))}
          />
        ),
    },
    // 配额 / 并发 / 上限 / 受限原因 / 带宽 / 延迟 都是**压测侧**指标，
    // monitor 节点没有这些数据，显示 0 会让人误以为它在压测但没跑起来 —— 一律留空。
    { key: 'quota', title: '配额', numeric: true, sortValue: (s) => s.quota, render: (s) => (isMonitor(s) ? dash : s.quota) },
    { key: 'actual', title: '实际并发', numeric: true, sortValue: (s) => s.actual, render: (s) => (isMonitor(s) ? dash : s.actual) },
    {
      key: 'limit',
      title: '受限原因',
      sortValue: (s) => s.limit_reason,
      render: (s) => (isMonitor(s) ? dash : s.limit_reason || <span className="table__muted">—</span>),
    },
    {
      key: 'bw',
      title: '带宽上限(Gbit/s)',
      numeric: true,
      sortValue: (s) => s.bandwidth_limit_bps,
      render: (s) => (
        <input
          type="number"
          min={0}
          step={0.1}
          defaultValue={(s.bandwidth_limit_bps ?? 0) / 1e9}
          style={{ width: 88 }}
          // 0 = 继承全局缺省标称带宽（不是「不限流」）。
          title="0 表示继承全局缺省标称带宽（在「设置」页配置）"
          onBlur={(e) =>
            act(
              () =>
                api.setSlaveSettings(
                  s.id,
                  Math.round(Number(e.target.value) * 1e9),
                  s.disk_watermark || 0.9,
                ),
              '带宽上限已更新',
            )
          }
        />
      ),
    },
    {
      key: 'watermark',
      title: '磁盘水位',
      numeric: true,
      sortValue: (s) => s.disk_watermark,
      render: (s) => (
        <input
          type="number"
          min={0.1}
          max={1}
          step={0.05}
          defaultValue={s.disk_watermark || 0.9}
          style={{ width: 80 }}
          onBlur={(e) =>
            act(
              () =>
                api.setSlaveSettings(
                  s.id,
                  s.bandwidth_limit_bps ?? 0,
                  Number(e.target.value),
                ),
              '磁盘水位已更新',
            )
          }
        />
      ),
    },
    {
      key: 'bw_now',
      title: '当前带宽',
      numeric: true,
      sortValue: (s) => s.bandwidth.upload_bps + s.bandwidth.download_bps,
      render: (s) =>
        isMonitor(s) ? (
          // monitor 节点不跑压测，没有上传/下载流量。
          dash
        ) : (
          <span className="num" title={`上传 ${formatRate(s.bandwidth.upload_bps)} · 下载 ${formatRate(s.bandwidth.download_bps)}`}>
            {formatRate(s.bandwidth.upload_bps + s.bandwidth.download_bps)}
          </span>
        ),
    },
    {
      key: 'os',
      title: 'CPU / 内存',
      numeric: true,
      sortValue: (s) => s.os.cpu_percent,
      render: (s) => (
        <div>
          <div className="num">{s.os.cpu_percent.toFixed(1)}%</div>
          <div className="num table__muted">{formatBytes(s.os.mem_used_bytes)}</div>
        </div>
      ),
    },
    {
      key: 'ops',
      title: '操作',
      render: (s) => (
        <div className="row row--tight">
          {s.state === 'pending' ? (
            <button className="btn btn--sm" onClick={() => act(() => api.trust(s.id), '已信任该 slave')}>
              信任
            </button>
          ) : null}
          {s.state !== 'revoked' ? (
            <button className="btn btn--danger btn--sm" onClick={() => act(() => api.revoke(s.id), '已吊销')}>
              吊销
            </button>
          ) : null}
        </div>
      ),
    },
  ];

  const pending = slaves.filter((s) => s.state === 'pending');
  const revoked = slaves.filter((s) => s.state === 'revoked');
  const monitors = slaves.filter((s) => isMonitor(s));
  const workers = slaves.filter((s) => !isMonitor(s));
  const workersOnline = workers.filter((s) => s.online && s.state === 'trusted').length;
  const monitorsOnline = monitors.filter((s) => s.online && s.state === 'trusted').length;
  const totalBwLimit = workers.reduce((sum, s) => sum + (s.bandwidth_limit_bps ?? 0), 0);

  /** purgeRevoked 批量删除所有已吊销节点（明确确认，避免误删）。 */
  const purgeRevoked = async () => {
    if (revoked.length === 0) {
      return;
    }
    if (!(await confirmDialog({ title: '确认删除', message: `确认删除全部 ${revoked.length} 个已吊销的 slave？`, confirmText: '删除', tone: 'danger' }))) {
      return;
    }
    setError('');
    setMessage('');
    try {
      for (const s of revoked) {
        await api.purgeSlave(s.id);
      }
      await reload();
      setMessage(`已删除 ${revoked.length} 个已吊销的 slave`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '删除失败');
    }
  };

  return (
    <>
      <PageHeader
        title="Slave 管理"
        actions={
          <div className="row row--tight">
            <button className="btn btn--secondary btn--sm" onClick={() => void reload()}>
              刷新
            </button>
            <button
              className="btn btn--sm"
              onClick={() => act(() => api.evenWeights(), '权重已一键均分')}
              disabled={workers.length === 0}
            >
              权重均分
            </button>
            {revoked.length > 0 ? (
              <button className="btn btn--danger btn--sm" onClick={() => void purgeRevoked()}>
                清理已吊销（{revoked.length}）
              </button>
            ) : null}
          </div>
        }
      />

      {error ? <Notice tone="danger">{error}</Notice> : null}
      {message ? <Notice tone="ok">{message}</Notice> : null}
      {revoked.length > 0 ? (
        <Notice tone="warn">
          有 {revoked.length} 个已吊销节点，可直接在状态列点「删除」，或用右上角「清理已吊销」批量删除。
        </Notice>
      ) : null}

      {pending.length > 0 ? (
        <Notice tone="warn">
          有 {pending.length} 个 slave 等待人工确认。信任前请核对主机名与角色，
          确认无误后再点击「信任」——信任后该节点才会按其角色生效
          （压测节点参与压测，监控节点开始上报 OS 指标）。
        </Notice>
      ) : null}

      <Panel title="节点列表" flush>
        <DataTable
          columns={columns}
          rows={slaves}
          rowKey={(s) => s.id}
          defaultSort={{ key: 'name', dir: 'asc' }}
          empty="暂无 slave 接入。用引导码在 slave 侧启动后，这里会出现待确认节点。"
        />
      </Panel>

      {slaves.length > 0 ? (
        <Panel title="汇总">
          <div className="dl">
            <div className="dl__item">
              <span className="dl__label">节点总数</span>
              <span className="dl__value">{slaves.length}</span>
            </div>
            <div className="dl__item">
              <span className="dl__label">压测在线</span>
              <span className="dl__value">
                {workersOnline} / {workers.length}
              </span>
            </div>
            <div className="dl__item">
              <span className="dl__label">监控在线</span>
              <span className="dl__value">
                {monitorsOnline} / {monitors.length}
              </span>
            </div>
            <div className="dl__item">
              <span className="dl__label">可信</span>
              <span className="dl__value">{slaves.filter((s) => s.state === 'trusted').length}</span>
            </div>
            <div className="dl__item">
              <span className="dl__label">待确认</span>
              <span className="dl__value">{pending.length}</span>
            </div>
            <div className="dl__item">
              <span className="dl__label">已吊销</span>
              <span className="dl__value">{revoked.length}</span>
            </div>
            <div className="dl__item">
              <span className="dl__label">带宽上限合计</span>
              <span className="dl__value">
                {totalBwLimit > 0 ? formatBits(totalBwLimit) : '继承全局缺省'}
              </span>
            </div>
          </div>
        </Panel>
      ) : null}
    </>
  );
}
