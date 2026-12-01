/**
 * 并发压测页：通用（上传/下载/混合）场景的创建、调并发与停止。
 *
 * 页面分两栏：
 *   - 左：**任务创建表单**（形态、目标、文件、并发、过渡时长）；
 *   - 右：**运行中任务的实时图表与控制**（调并发 / 优雅停止 / 强制中止）。
 *
 * 实时图表与总览页共用同一份 SSE 帧流（state/live），切页不会丢曲线。
 */
import { useEffect, useMemo, useState } from 'react';

import { api, ApiError } from '../api/client';
import { BandwidthStack } from '../charts/BandwidthStack';
import { MonitorCharts } from '../charts/MonitorCharts';
import { TimeSeries } from '../charts/TimeSeries';
import { Field, Notice, NumberInput, PageHeader, Panel } from '../components/ui';
import { RunningTaskPanel } from '../components/RunningTaskPanel';
import { MonitorFlowTop } from '../components/MonitorFlowTop';
import { formatMs, formatNumber, formatRate } from '../lib/format';
import {
  buildConcurrencySeries,
  buildLatencySeries,
  buildMonitorSeries,
  buildSliceSeries,
  buildTpsSeries,
  filterSlices,
  trimFrames,
} from '../lib/series';
import { useFormResources } from '../lib/useFormResources';
import { useRunningTask } from '../lib/useRunningTask';
import { useGlobalDefaults } from '../lib/useGlobalDefaults';
import { useLiveFrames, useLiveMeta } from '../state/live';
import { useChartTheme } from '../state/theme';
import { useAutoDismiss } from '../lib/useAutoDismiss';

/** Kind 是通用场景的形态。 */
type Kind = 'generic_upload' | 'generic_download' | 'generic_mixed';

/** Concurrent 是并发压测页。 */
export default function Concurrent(): JSX.Element {
  const theme = useChartTheme();
  const frames = useLiveFrames();
  const meta = useLiveMeta();
  const res = useFormResources();
  const runningTask = useRunningTask();
  const defaults = useGlobalDefaults();

  const [name, setName] = useState('并发压测');
  const [kind, setKind] = useState<Kind>('generic_upload');
  const [targetId, setTargetId] = useState('');
  const [baseUrl, setBaseUrl] = useState('');
  const [repoPath, setRepoPath] = useState('');
  const [credentialId, setCredentialId] = useState('');
  const [fileSize, setFileSize] = useState(10);
  const [uploadPercent, setUploadPercent] = useState(30);
  const [uploadMode, setUploadMode] = useState<'dedup' | 'unique'>('dedup');
  const [uniquePath, setUniquePath] = useState(false);
  const [concurrency, setConcurrency] = useState(100);
  const [rampSeconds, setRampSeconds] = useState(defaults.rampSeconds);

  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  // 选中已保存的目标时，自动带出地址/仓库/凭据。
  useEffect(() => {
    if (!targetId) {
      return;
    }
    const t = res.targets.find((x) => x.id === targetId);
    if (!t) {
      return;
    }
    setBaseUrl(t.base_url);
    setRepoPath(t.repo_path);
    if (t.credential_id) {
      setCredentialId(t.credential_id);
    }
  }, [targetId, res.targets]);

  // 目标变化时同步默认并发数，便于直接点「调整」。
  useEffect(() => {
  }, [concurrency]);

  // 全局缺省过渡时长加载完成后同步到表单（用户在设置页改过才生效）。
  useEffect(() => {
    setRampSeconds(defaults.rampSeconds);
  }, [defaults.rampSeconds]);

  const windowed = useMemo(() => trimFrames(frames), [frames]);
  const sliceData = useMemo(() => buildSliceSeries(windowed), [windowed]);
  const conc = useMemo(() => buildConcurrencySeries(windowed), [windowed]);
  const lat = useMemo(() => buildLatencySeries(windowed), [windowed]);
  const tpsSeries = useMemo(() => buildTpsSeries(windowed), [windowed]);
  const monitor = useMemo(() => buildMonitorSeries(windowed), [windowed]);
  const workerSlices = useMemo(() => filterSlices(sliceData.slices, 'worker'), [sliceData.slices]);
  const monitorSlices = useMemo(() => filterSlices(sliceData.slices, 'monitor'), [sliceData.slices]);
  const last = windowed.length > 0 ? windowed[windowed.length - 1] : null;
  const prev = windowed.length > 1 ? windowed[windowed.length - 2] : null;
  const currentTps =
    last && prev && last.ts > prev.ts
      ? Math.max(0, (last.completedOk - prev.completedOk) / ((last.ts - prev.ts) / 1000))
      : 0;
  const errorRate = last && last.attemptsTotal > 0 ? last.attemptsFailed / last.attemptsTotal : 0;

  const submit = async () => {
    setMessage('');
    setError('');
    setBusy(true);
    try {
      const res2 = await api.createGenericTask({
        name,
        kind,
        target_id: targetId || undefined,
        base_url: baseUrl,
        repo_path: repoPath,
        credential_id: credentialId || undefined,
        file_size: Math.round(fileSize * 1024 * 1024),
        // 文件数与槽位一一对应：直接用目标并发，不再让用户单独配置。
        file_count: concurrency,
        upload_percent: kind === 'generic_mixed' ? uploadPercent : 0,
        upload_mode: kind === 'generic_upload' ? uploadMode : undefined,
        unique_path: kind === 'generic_upload' && uploadMode === 'unique' ? uniquePath : false,
        target_concurrency: concurrency,
        ramp_seconds: rampSeconds,
      });
      setMessage(`任务已启动：${res2.id}`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '创建任务失败');
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <PageHeader title="并发压测" />

      <div className="grid-sidebar">
        <Panel title="新建任务">
          <Field label="名称">
            <input value={name} onChange={(e) => setName(e.target.value)} />
          </Field>

          <Field label="形态">
            <select value={kind} onChange={(e) => setKind(e.target.value as Kind)}>
              <option value="generic_upload">纯上传</option>
              <option value="generic_download">纯下载</option>
              <option value="generic_mixed">混合（按上传占比）</option>
            </select>
          </Field>

          <Field label="已保存目标">
            <select
              value={targetId}
              onChange={(e) => {
                setTargetId(e.target.value);
                if (e.target.value === '') {
                  setBaseUrl('');
                  setRepoPath('');
                }
              }}
            >
              <option value="">（手工填写）</option>
              {res.targets.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.name} · {t.base_url}
                </option>
              ))}
            </select>
          </Field>

          <Field label="目标地址">
            <input
              value={baseUrl}
              placeholder="http://artifactory:8081/artifactory"
              onChange={(e) => setBaseUrl(e.target.value)}
            />
          </Field>

          <Field label="仓库路径">
            <input value={repoPath} placeholder="bench-local" onChange={(e) => setRepoPath(e.target.value)} />
          </Field>

          <Field label="凭据">
            <select value={credentialId} onChange={(e) => setCredentialId(e.target.value)}>
              <option value="">（无）</option>
              {res.credentials.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name} · {c.masked}
                </option>
              ))}
            </select>
          </Field>

          <div className="form-grid">
            <Field label="文件大小(MiB)">
              <NumberInput value={fileSize} min={1} onChange={setFileSize} />
            </Field>
          </div>

          {kind === 'generic_mixed' ? (
            <Field label="上传占比(%)">
              <NumberInput value={uploadPercent} min={0} max={100} onChange={setUploadPercent} />
            </Field>
          ) : null}

          {kind === 'generic_upload' ? (
            <>
              <Field label="上传内容" hint="复用内容更快，但第 2 次起可能命中 Artifactory 去重；每次唯一会流式生成新内容">
                <select
                  value={uploadMode}
                  onChange={(e) => {
                    const mode = e.target.value as 'dedup' | 'unique';
                    setUploadMode(mode);
                    if (mode !== 'unique') setUniquePath(false);
                  }}
                >
                  <option value="dedup">复用内容（默认，测网络/并发）</option>
                  <option value="unique">每次唯一（真实写入，客户端生成）</option>
                </select>
              </Field>

              {uploadMode === 'unique' ? (
                <Field
                  label="每次唯一文件名"
                  hint="每个请求生成独立对象路径，避免反复覆盖同一文件；会持续产生大量测试对象，仅建议短时运行。"
                >
                  <label className="row row--tight" style={{ cursor: 'pointer' }}>
                    <input
                      type="checkbox"
                      checked={uniquePath}
                      onChange={(e) => setUniquePath(e.target.checked)}
                    />
                    <span>每个请求使用独立文件名（不覆盖旧对象）</span>
                  </label>
                </Field>
              ) : null}
            </>
          ) : null}

          <div className="form-grid">
            <Field label="目标并发">
              <NumberInput value={concurrency} min={1} onChange={setConcurrency} />
            </Field>
            <Field label="过渡时长(s)" hint="0 表示立即拉满">
              <NumberInput value={rampSeconds} min={0} onChange={setRampSeconds} />
            </Field>
          </div>

          {runningTask ? (
            <Notice tone="info">
              当前任务运行中：{runningTask.name || runningTask.id}。启动按钮已禁用，可在右侧停止后重新启动。
            </Notice>
          ) : null}

          <button
            className="btn btn--block"
            onClick={submit}
            disabled={busy || !baseUrl || !!runningTask}
          >
            {busy ? '启动中…' : runningTask ? '任务运行中' : '启动压测'}
          </button>

          {message ? <Notice tone="ok">{message}</Notice> : null}
          {error ? <Notice tone="danger">{error}</Notice> : null}

          {kind === 'generic_upload' && uploadMode === 'unique' && uniquePath ? (
            <Notice tone="danger">
              <strong>独立文件名模式：</strong>每个请求都会新建对象（例如 1-时间戳.data），不会覆盖旧对象，也不会触发同一路径的 auto-trashcan 冲突。但该模式会持续产生大量测试文件，可能快速占满 Artifactory 存储；请使用短时任务、控制并发，并在结束后清理测试路径。
            </Notice>
          ) : (
            <Notice tone="warn">
              {uploadMode === 'unique' && kind === 'generic_upload'
                ? '每次上传都会流式生成唯一内容（前 32 字节唯一），避免 Artifactory 去重；但文件名仍固定，会反复覆盖同一路径。该模式会持续上传，可能快速占满 Artifactory 存储，请使用短时任务并监控磁盘。'
                : '内容库按 slave 隔离并跨测试复用，第 2 次起的上传会命中 Artifactory 内容去重（不产生真实写盘）。如需测真实写入，请切换为“每次唯一”。'}
            </Notice>
          )}
        </Panel>

        <div className="stack">
          <RunningTaskPanel
            kinds={['generic_upload', 'generic_download', 'generic_mixed']}
            allowAdjustConcurrency
            rampSeconds={rampSeconds}
          />

          {last ? (
            <Panel title="当前累计">
              <div className="dl">
                <div className="dl__item">
                  <span className="dl__label">上传带宽</span>
                  <span className="dl__value">{formatRate(last.uploadBps)}</span>
                </div>
                <div className="dl__item">
                  <span className="dl__label">下载带宽</span>
                  <span className="dl__value">{formatRate(last.downloadBps)}</span>
                </div>
                <div className="dl__item">
                  <span className="dl__label">总带宽</span>
                  <span className="dl__value">{formatRate(last.uploadBps + last.downloadBps)}</span>
                </div>
                <div className="dl__item">
                  <span className="dl__label">TPS</span>
                  <span className="dl__value">{currentTps.toFixed(1)}</span>
                </div>
                <div className="dl__item">
                  <span className="dl__label">错误率</span>
                  <span className="dl__value">{(errorRate * 100).toFixed(2)}%</span>
                </div>
                <div className="dl__item">
                  <span className="dl__label">尝试 / 失败</span>
                  <span className="dl__value">
                    {formatNumber(last.attemptsTotal)} / {formatNumber(last.attemptsFailed)}
                  </span>
                </div>
                <div className="dl__item">
                  <span className="dl__label">完成成功</span>
                  <span className="dl__value">{formatNumber(last.completedOk)}</span>
                </div>
                <div className="dl__item">
                  <span className="dl__label">p95</span>
                  <span className="dl__value">{formatMs(last.p95)}</span>
                </div>
              </div>
            </Panel>
          ) : null}

          <Panel title="并发" subtitle="目标 / 实际">
            <TimeSeries
              theme={theme}
              height={220}
              series={[
                {
                  id: 'c-target',
                  label: '目标并发',
                  dashed: true,
                  points: conc.ts.map((t, i) => ({ ts: t, value: conc.target[i] })),
                },
                {
                  id: 'c-actual',
                  label: '实际并发',
                  area: true,
                  points: conc.ts.map((t, i) => ({ ts: t, value: conc.actual[i] })),
                },
              ]}
            />
          </Panel>

          <Panel title="TPS" subtitle="每秒完成成功数（左轴） / 失败率（右轴）">
            <TimeSeries
              theme={theme}
              height={200}
              rightUnit="%"
              series={[
                {
                  id: 'c-tps',
                  label: 'TPS',
                  area: true,
                  points: tpsSeries.ts.map((t, i) => ({ ts: t, value: tpsSeries.tps[i] })),
                },
                {
                  id: 'c-failure-rate',
                  label: '失败率',
                  color: theme.danger,
                  unit: '%',
                  axis: 'right',
                  points: tpsSeries.ts.map((t, i) => ({ ts: t, value: tpsSeries.failureRate[i] })),
                },
              ]}
            />
          </Panel>

          <Panel title="压测带宽" subtitle="上传为正、下载为负（聚合自压测节点）">
            <BandwidthStack ts={sliceData.ts} slices={workerSlices} theme={theme} height={240} />
          </Panel>

          <Panel title="监控节点网卡带宽" subtitle="聚合自监控节点（monitor）：上方为发送、下方为接收">
            <BandwidthStack ts={sliceData.ts} slices={monitorSlices} theme={theme} height={240} />
          </Panel>

          <Panel title="延迟分位" subtitle="所有 slave 的请求合并后计算">
            <TimeSeries
              theme={theme}
              height={200}
              unit="ms"
              series={[
                { id: 'l-p50', label: 'p50', points: lat.ts.map((t, i) => ({ ts: t, value: lat.p50[i] })) },
                { id: 'l-p95', label: 'p95', points: lat.ts.map((t, i) => ({ ts: t, value: lat.p95[i] })) },
                { id: 'l-p99', label: 'p99', points: lat.ts.map((t, i) => ({ ts: t, value: lat.p99[i] })) },
              ]}
            />
          </Panel>

          <Panel title="监控节点资源" subtitle="以下指标全部聚合自 monitor 节点">
            <MonitorCharts data={monitor} theme={theme} compact />
          </Panel>

          <MonitorFlowTop items={meta.snapshot?.monitor_flows ?? []} />

        </div>
      </div>
    </>
  );
}
