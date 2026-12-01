/**
 * 全局设置页：运行参数、带宽上限、管理密码、引导码。
 *
 * 设置项对应后端 GET/PUT /api/v1/settings 的键值表；
 * 每个键由后端定义缺省值（internal/storage/target.go 的 DefaultSettings），
 * 这里只呈现有明确语义的键，避免暴露内部实现键。
 */
import { useEffect, useState } from 'react';

import { api, ApiError } from '../api/client';
import type { CleanupFilesResult } from '../api/client';
import { Field, Notice, NumberInput, PageHeader, Panel } from '../components/ui';
import { confirmDialog } from '../lib/confirm';
import { formatBits, formatBytes, formatNumber } from '../lib/format';
import { useAutoDismiss } from '../lib/useAutoDismiss';

/** Settings 是全局设置页。 */
export default function Settings(): JSX.Element {
  const [settings, setSettings] = useState<Record<string, string>>({});
  const [bootstrap, setBootstrap] = useState('');
  const [bootstrapRevoked, setBootstrapRevoked] = useState(false);
  const [oldPassword, setOldPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);
  const [error, setError] = useState('');
  // 清理历史数据
  const [keepDays, setKeepDays] = useState(30);
  const [cleaning, setCleaning] = useState(false);
  const [cleanResult, setCleanResult] = useState<{ deleted_tasks: number; deleted_samples: number } | null>(null);
  // 清理 slave 本地压测文件
  const [fileKeepDays, setFileKeepDays] = useState(30);
  const [fileCleaning, setFileCleaning] = useState(false);
  const [fileResult, setFileResult] = useState<CleanupFilesResult | null>(null);

  useEffect(() => {
    api.settings().then(setSettings).catch(() => undefined);
    api
      .bootstrap()
      .then((b) => {
        setBootstrap(b.bootstrap);
        setBootstrapRevoked(b.revoked);
      })
      .catch(() => undefined);
  }, []);

  const set = (key: string, value: string) => {
    setSettings((prev) => ({ ...prev, [key]: value }));
  };

  const save = async () => {
    setMessage('');
    setError('');
    try {
      await api.putSettings(settings);
      setMessage('设置已保存');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '保存失败');
    }
  };

  const changePassword = async () => {
    setMessage('');
    setError('');
    try {
      await api.changePassword(oldPassword, newPassword);
      setMessage('密码已修改，请重新登录');
      setOldPassword('');
      setNewPassword('');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '修改失败');
    }
  };

  const rotate = async () => {
    setMessage('');
    setError('');
    try {
      const res = await api.rotateBootstrap();
      setBootstrap(res.bootstrap);
      setBootstrapRevoked(false);
      setMessage('引导码已轮换，旧引导码立即失效');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '轮换失败');
    }
  };

  /** cleanupData 按保留天数清理历史数据。 */
  const cleanupData = async () => {
    setError('');
    setCleanResult(null);
    const label = `确认清理 ${keepDays} 天前的历史数据？\n\n· 任务与报告将被删除（不可恢复）\n· 采样点会一并清理\n\n建议先确认报告已导出。`;
    if (!(await confirmDialog({ title: '确认清理', message: label, confirmText: '清理', tone: 'danger' }))) {
      return;
    }
    setCleaning(true);
    try {
      const r = await api.cleanupData(keepDays, true);
      setCleanResult(r);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '清理失败');
    } finally {
      setCleaning(false);
    }
  };

  /** cleanupSlaveFiles 清理 worker 本地生成的压测文件。 */
  const cleanupSlaveFiles = async () => {
    setError('');
    setFileResult(null);
    const label = `确认清理 slave 上 ${fileKeepDays} 天前的压测文件？\n\n· 只会删除修改时间早于该天数的文件\n· 任务运行中时无法清理\n· 删除后下次任务会重新生成文件`;
    if (!(await confirmDialog({ title: '确认清理', message: label, confirmText: '清理', tone: 'danger' }))) {
      return;
    }
    setFileCleaning(true);
    try {
      setFileResult(await api.cleanupSlaveFiles(fileKeepDays));
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '清理 slave 文件失败');
    } finally {
      setFileCleaning(false);
    }
  };

  const fileStats = (() => {
    if (!fileResult) {
      return null;
    }
    const results = fileResult.results;
    return {
      files: results.reduce((sum, r) => sum + r.files_removed, 0),
      bytes: results.reduce((sum, r) => sum + r.bytes_freed, 0),
      failed: results.filter((r) => r.error).length,
    };
  })();

  return (
    <>
      <PageHeader
        title="设置"
        actions={
          <button className="btn btn--sm" onClick={save}>
            保存设置
          </button>
        }
      />

      {message ? <Notice tone="ok">{message}</Notice> : null}
      {error ? <Notice tone="danger">{error}</Notice> : null}

      <div className="grid-2" style={{ alignItems: 'start' }}>
        <Panel title="运行参数">
          <Field
            label="过渡时长(s)"
            hint="并发爬坡时长，0 表示立即拉满。作为新建任务时的缺省过渡时长使用。"
          >
            <NumberInput
              value={Number(settings.ramp_seconds ?? 30)}
              min={0}
              onChange={(v) => set('ramp_seconds', String(v))}
            />
          </Field>

          <Field label="上报间隔(ms)" hint="slave 指标上报与心跳的间隔，默认 1000ms">
            <NumberInput
              value={Number(settings.report_interval_ms ?? 1000)}
              min={100}
              step={100}
              onChange={(v) => set('report_interval_ms', String(v))}
            />
          </Field>

          <Field
            label="停止超时(s)"
            hint="优雅停止时等待在途请求完成的上限。取范围 5~300 秒，超出后端会回退到 30 秒。"
          >
            <NumberInput
              value={Number(settings.stop_timeout_seconds ?? 30)}
              min={5}
              max={300}
              onChange={(v) => set('stop_timeout_seconds', String(v))}
            />
          </Field>

          <Field
            label="掉线判定(s)"
            hint="超过该时长未上报即判定 slave 掉线。当前后端未接入该设置（固定 15s），此处仅展示缺省值。"
          >
            <NumberInput
              value={Number(settings.offline_timeout_seconds ?? 15)}
              min={1}
              disabled
              onChange={(v) => set('offline_timeout_seconds', String(v))}
            />
          </Field>

          <Field
            label="请求明细"
            hint="开启后 slave 会上报每次请求的 URL/状态/耗时/字节，可在历史报告导出 CSV。数据量很大，建议只在排查时开启。"
          >
            <label className="row row--tight" style={{ cursor: 'pointer' }}>
              <input
                type="checkbox"
                checked={settings.request_log_enabled === '1'}
                onChange={(e) => set('request_log_enabled', e.target.checked ? '1' : '0')}
              />
              <span>记录所有请求明细</span>
            </label>
          </Field>

          <Field label="采样保留(h)" hint="历史采样点的保留时长">
            <NumberInput
              value={Number(settings.sample_retention_hours ?? 48)}
              min={1}
              onChange={(v) => set('sample_retention_hours', String(v))}
            />
          </Field>

          <Field
            label="缺省标称带宽(Gbit/s)"
            hint={
              settings.bandwidth_limit_bps
                ? `当前 ${formatBits(Number(settings.bandwidth_limit_bps))}`
                : '当前未设置'
            }
          >
            <NumberInput
              value={Number(settings.bandwidth_limit_bps ?? 0) / 1e9}
              min={0}
              step={0.1}
              onChange={(v) => set('bandwidth_limit_bps', String(Math.round(v * 1e9)))}
            />
          </Field>

          <p className="field__hint">
            带宽限流按「标称带宽的 80%」触发、降到 70% 以下解除（共识 §7.11）。
            单个 slave 可在「Slave 管理」页覆盖，<strong>覆盖值 0 = 继承本项</strong>；
            <strong>把本项设为 0 才是真正的不限流</strong>（缺省 1 Gbit/s）。
          </p>
        </Panel>

        <div className="stack">
          <Panel title="清理历史数据" subtitle="按保留天数释放数据库与 slave 磁盘空间">
            <div className="cleanup-section">
              <div className="cleanup-section__head">
                <span>数据库历史</span>
                <span className="field__hint">任务、报告与采样点</span>
              </div>
              <div className="cleanup-form">
                <Field label="保留天数" hint="更早的任务与采样点会被删除">
                  <NumberInput value={keepDays} min={1} onChange={setKeepDays} />
                </Field>
                <button className="btn btn--danger btn--sm" onClick={cleanupData} disabled={cleaning}>
                  {cleaning ? '清理中…' : '清理数据库'}
                </button>
              </div>
              {cleanResult ? (
                <Notice tone="ok">
                  已删除任务 {formatNumber(cleanResult.deleted_tasks)} 个、采样点{' '}
                  {formatNumber(cleanResult.deleted_samples)} 条。
                </Notice>
              ) : null}
            </div>

            <div className="cleanup-section">
              <div className="cleanup-section__head">
                <span>slave 压测文件</span>
                <span className="field__hint">worker 本地生成的内容库与工作文件</span>
              </div>
              <div className="cleanup-form">
                <Field label="保留天数" hint="只删除修改时间早于该天数的文件">
                  <NumberInput value={fileKeepDays} min={1} onChange={setFileKeepDays} />
                </Field>
                <button className="btn btn--danger btn--sm" onClick={cleanupSlaveFiles} disabled={fileCleaning}>
                  {fileCleaning ? '清理中…' : '清理 slave 文件'}
                </button>
              </div>
              {fileResult && fileStats ? (
                <Notice
                  tone={
                    fileStats.failed > 0 || fileResult.sent === 0
                      ? 'danger'
                      : fileResult.pending > 0
                        ? 'warn'
                        : 'ok'
                  }
                >
                  已下发 {fileResult.sent} 个节点
                  {fileResult.skipped > 0 ? `，跳过 ${fileResult.skipped} 个` : ''}
                  ：删除 {formatNumber(fileStats.files)} 个文件，释放 {formatBytes(fileStats.bytes)}
                  {fileResult.pending > 0 ? `；${fileResult.pending} 个节点尚未返回结果` : ''}
                  {fileStats.failed > 0 ? `；${fileStats.failed} 个节点失败` : ''}
                  。
                </Notice>
              ) : null}
              <p className="field__hint">清理会删除 worker 上过期文件；下次任务会按需重新生成，不影响历史报告。</p>
            </div>
          </Panel>

          <Panel title="接入引导码" subtitle="新 slave 首次接入时使用">
            <Field label="连接串">
              <input className="mono" readOnly value={`afb://${bootstrap}@<master>:<port>`} />
            </Field>
            <div className="row row--tight">
              <button className="btn btn--secondary btn--sm" onClick={rotate}>
                轮换引导码
              </button>
              {bootstrapRevoked ? (
                <span className="badge badge--danger">已吊销</span>
              ) : (
                <span className="badge badge--ok">有效</span>
              )}
            </div>
            <p className="field__hint" style={{ marginTop: 'var(--space-3)' }}>
              引导码用于新 slave 首次接入；已接入的 slave 使用各自的专属 token，不受轮换影响。
              轮换后旧引导码立即失效。
            </p>
          </Panel>

          <Panel title="管理密码">
            <Field label="原密码">
              <input
                type="password"
                value={oldPassword}
                autoComplete="current-password"
                onChange={(e) => setOldPassword(e.target.value)}
              />
            </Field>
            <Field label="新密码" hint="至少 8 位">
              <input
                type="password"
                value={newPassword}
                autoComplete="new-password"
                onChange={(e) => setNewPassword(e.target.value)}
              />
            </Field>
            <button
              className="btn"
              onClick={changePassword}
              disabled={!oldPassword || newPassword.length < 8}
            >
              修改密码
            </button>
            <p className="field__hint" style={{ marginTop: 'var(--space-3)' }}>
              修改密码会清除当前浏览器的会话 Cookie，需要重新登录。
            </p>
          </Panel>
        </div>
      </div>

    </>
  );
}
