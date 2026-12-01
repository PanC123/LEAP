/**
 * HTTP 拨测页：指定 URL + 认证 + 并发数。
 *
 * 语义（设计共识 §7.1）：拨测与通用并发压测共享同一调度引擎与指标模型，
 * 只是请求构造不同（不涉及文件，走 GET/HEAD 等轻量请求）。
 */
import { useEffect, useMemo, useState } from 'react';

import { api, ApiError } from '../api/client';
import { BandwidthStack } from '../charts/BandwidthStack';
import { MonitorCharts } from '../charts/MonitorCharts';
import { TimeSeries } from '../charts/TimeSeries';
import { Field, Notice, NumberInput, PageHeader, Panel } from '../components/ui';
import { RunningTaskPanel } from '../components/RunningTaskPanel';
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
import { useLiveFrames } from '../state/live';
import { useChartTheme } from '../state/theme';
import { useAutoDismiss } from '../lib/useAutoDismiss';

/** Probe 是 HTTP 拨测页。 */
export default function Probe(): JSX.Element {
  const theme = useChartTheme();
  const frames = useLiveFrames();
  const res = useFormResources();
  const runningTask = useRunningTask();
  const defaults = useGlobalDefaults();

  const [name, setName] = useState('HTTP 拨测');
  // URL 模式：'manual' 手写完整 URL；'target' 选 Artifactory 目标 + 补充上下文根。
  const [urlMode, setUrlMode] = useState<'manual' | 'target'>('manual');
  const [url, setUrl] = useState('');
  const [targetId, setTargetId] = useState('');
  const [contextPath, setContextPath] = useState('/api/system/ping');
  const [method, setMethod] = useState('GET');
  const [body, setBody] = useState('');
  const [bodyType, setBodyType] = useState('json');
  const [headerKey, setHeaderKey] = useState('');
  const [headerValue, setHeaderValue] = useState('');
  const [headers, setHeaders] = useState<Record<string, string>>({});
  const [credentialId, setCredentialId] = useState('');
  const [concurrency, setConcurrency] = useState(10);
  const [rampSeconds, setRampSeconds] = useState(defaults.rampSeconds);
  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  // 带请求体的方法（GET/HEAD 按惯例不带 body，但允许用户自行选择）。
  const canHaveBody = method !== 'GET' && method !== 'HEAD';

  // 全局缺省过渡时长加载完成后同步到表单。
  useEffect(() => {
    setRampSeconds(defaults.rampSeconds);
  }, [defaults.rampSeconds]);

  const windowed = useMemo(() => trimFrames(frames), [frames]);
  const sliceData = useMemo(() => buildSliceSeries(windowed), [windowed]);
  const conc = useMemo(() => buildConcurrencySeries(windowed), [windowed]);
  const tpsSeries = useMemo(() => buildTpsSeries(windowed), [windowed]);
  const monitor = useMemo(() => buildMonitorSeries(windowed), [windowed]);
  const workerSlices = useMemo(() => filterSlices(sliceData.slices, 'worker'), [sliceData.slices]);
  const monitorSlices = useMemo(() => filterSlices(sliceData.slices, 'monitor'), [sliceData.slices]);
  const lat = useMemo(() => buildLatencySeries(windowed), [windowed]);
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
      const r = await api.createProbeTask({
        name,
        url: urlMode === 'manual' ? url.trim() : '',
        target_id: urlMode === 'target' ? targetId || undefined : undefined,
        context_path: urlMode === 'target' ? contextPath.trim() : undefined,
        method,
        headers: Object.keys(headers).length > 0 ? headers : undefined,
        body: canHaveBody && body.trim() !== '' ? body : undefined,
        body_type: canHaveBody && body.trim() !== '' ? bodyType : undefined,
        credential_id: credentialId || undefined,
        target_concurrency: concurrency,
        ramp_seconds: rampSeconds,
      });
      setMessage(`拨测任务已启动：${r.id}`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '创建任务失败');
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <PageHeader title="HTTP 拨测" />

      <div className="grid-sidebar">
        <Panel title="新建拨测任务">
          <Field label="名称">
            <input value={name} onChange={(e) => setName(e.target.value)} />
          </Field>

          <Field label="URL 来源">
            <div className="segmented">
              <button
                type="button"
                className={`segmented__item${urlMode === 'manual' ? ' is-active' : ''}`}
                onClick={() => setUrlMode('manual')}
              >
                手写 URL
              </button>
              <button
                type="button"
                className={`segmented__item${urlMode === 'target' ? ' is-active' : ''}`}
                onClick={() => setUrlMode('target')}
              >
                Artifactory 目标
              </button>
            </div>
          </Field>

          {urlMode === 'manual' ? (
            <Field label="完整 URL">
              <input
                className="input input--mono"
                value={url}
                placeholder="http://artifactory.example.com:8081/artifactory/api/system/ping"
                onChange={(e) => setUrl(e.target.value)}
              />
            </Field>
          ) : (
            <>
              <Field label="Artifactory 目标">
                <select value={targetId} onChange={(e) => setTargetId(e.target.value)}>
                  <option value="">（选择目标）</option>
                  {res.targets.map((t) => (
                    <option key={t.id} value={t.id}>
                      {t.name} · {t.base_url}
                    </option>
                  ))}
                </select>
              </Field>
              <Field label="上下文根">
                <input
                  className="input input--mono"
                  value={contextPath}
                  placeholder="/api/system/ping"
                  onChange={(e) => setContextPath(e.target.value)}
                />
              </Field>
            </>
          )}

          <Field label="方法">
            <select value={method} onChange={(e) => setMethod(e.target.value)}>
              <option value="GET">GET</option>
              <option value="HEAD">HEAD</option>
              <option value="POST">POST</option>
              <option value="PUT">PUT</option>
              <option value="PATCH">PATCH</option>
              <option value="DELETE">DELETE</option>
              <option value="OPTIONS">OPTIONS</option>
            </select>
          </Field>

          {canHaveBody ? (
            <>
              <Field label="请求体类型">
                <select value={bodyType} onChange={(e) => setBodyType(e.target.value)}>
                  <option value="json">JSON（application/json）</option>
                  <option value="text">文本（text/plain）</option>
                  <option value="form">表单（x-www-form-urlencoded）</option>
                  <option value="xml">XML（application/xml）</option>
                  <option value="html">HTML（text/html）</option>
                  <option value="raw">原始（二进制）</option>
                </select>
              </Field>
              <Field label="请求体">
                <textarea
                  className="input input--mono"
                  rows={5}
                  value={body}
                  placeholder={'{\n  "key": "value"\n}'}
                  onChange={(e) => setBody(e.target.value)}
                />
              </Field>
            </>
          ) : null}

          <Field label="自定义请求头">
            <div className="row row--tight">
              <input
                value={headerKey}
                placeholder="Header"
                style={{ maxWidth: 160 }}
                onChange={(e) => setHeaderKey(e.target.value)}
              />
              <input
                value={headerValue}
                placeholder="值"
                style={{ flex: 1 }}
                onChange={(e) => setHeaderValue(e.target.value)}
              />
              <button
                className="btn btn--secondary btn--sm"
                onClick={() => {
                  if (headerKey.trim() === '') {
                    return;
                  }
                  setHeaders((prev) => ({ ...prev, [headerKey]: headerValue }));
                  setHeaderKey('');
                  setHeaderValue('');
                }}
              >
                添加
              </button>
            </div>
            {Object.keys(headers).length > 0 ? (
              <div className="row row--tight" style={{ marginTop: 'var(--space-2)' }}>
                {Object.entries(headers).map(([k, v]) => (
                  <span
                    key={k}
                    className="badge badge--info"
                    onClick={() =>
                      setHeaders((prev) => {
                        const next = { ...prev };
                        delete next[k];
                        return next;
                      })
                    }
                    title="点击移除"
                  >
                    {k}: {v}
                  </span>
                ))}
              </div>
            ) : null}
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
            <Field label="并发">
              <NumberInput value={concurrency} min={1} onChange={setConcurrency} />
            </Field>
            <Field label="过渡时长(s)">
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
            disabled={
              busy ||
              !!runningTask ||
              (urlMode === 'manual' ? url.trim() === '' : targetId === '')
            }>
            {busy ? '启动中…' : runningTask ? '任务运行中' : '启动拨测'}
          </button>

          {message ? <Notice tone="ok">{message}</Notice> : null}
          {error ? <Notice tone="danger">{error}</Notice> : null}
        </Panel>

        <div className="stack">
          <RunningTaskPanel kinds={['http_probe']} />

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
                  id: 'probe-target',
                  label: '目标并发',
                  dashed: true,
                  points: conc.ts.map((t, i) => ({ ts: t, value: conc.target[i] })),
                },
                {
                  id: 'probe-actual',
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
                  id: 'probe-tps',
                  label: 'TPS',
                  area: true,
                  points: tpsSeries.ts.map((t, i) => ({ ts: t, value: tpsSeries.tps[i] })),
                },
                {
                  id: 'probe-failure-rate',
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
                { id: 'probe-p50', label: 'p50', points: lat.ts.map((t, i) => ({ ts: t, value: lat.p50[i] })) },
                { id: 'probe-p95', label: 'p95', points: lat.ts.map((t, i) => ({ ts: t, value: lat.p95[i] })) },
                { id: 'probe-p99', label: 'p99', points: lat.ts.map((t, i) => ({ ts: t, value: lat.p99[i] })) },
              ]}
            />
          </Panel>

          <Panel title="监控节点资源" subtitle="以下指标全部聚合自 monitor 节点">
            <MonitorCharts data={monitor} theme={theme} compact />
          </Panel>
        </div>
      </div>
    </>
  );
}
