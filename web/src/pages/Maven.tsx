/**
 * Maven 压测页：录制 Maven 依赖请求 → 导出/导入请求文件 → 并发回放。
 *
 * 录制由 master 执行 `mvn dependency:go-offline`，通过本地 recorder 抓取请求。
 * 回放只使用录制文件中的 GET/HEAD；302 后的 CDN 中间跳只作为 observations 导出。
 */
import { useCallback, useEffect, useState } from 'react';

import { api, ApiError, MavenRecording } from '../api/client';
import { Field, Notice, NumberInput, PageHeader, Panel, StatusBadge } from '../components/ui';
import { RunningTaskPanel } from '../components/RunningTaskPanel';
import { ToolIcon } from '../components/ToolIcon';
import { useFormResources } from '../lib/useFormResources';
import { useRunningTask } from '../lib/useRunningTask';
import { confirmDialog } from '../lib/confirm';
import { useAutoDismiss } from '../lib/useAutoDismiss';
import { useTranslate } from '../i18n';

/** Maven 是 Maven 压测页。 */
export default function Maven(): JSX.Element {
  const res = useFormResources();
  const tr = useTranslate();
  const runningTask = useRunningTask();

  const [recordings, setRecordings] = useState<MavenRecording[]>([]);
  const [loading, setLoading] = useState(true);
  const [name, setName] = useState('Maven 依赖录制');
  const [domain, setDomain] = useState('');
  const [mode, setMode] = useState<'pom' | 'gavc'>('pom');
  const [pom, setPom] = useState('');
  const [gavcs, setGavcs] = useState('');
  const [repo, setRepo] = useState('');
  const [recordCredentialId, setRecordCredentialId] = useState('');

  const [taskName, setTaskName] = useState('Maven 压测');
  const [recordingId, setRecordingId] = useState('');
  const [concurrency, setConcurrency] = useState(10);
  const [rampSeconds, setRampSeconds] = useState(10);
  const [credentialId, setCredentialId] = useState('');
  const [importName, setImportName] = useState('导入的 Maven 请求');
  const [importContent, setImportContent] = useState('');
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);
  const [error, setError] = useState('');

  const reload = useCallback(async () => {
    try {
      const rows = await api.mavenRecordings();
      setRecordings(rows);
      setError('');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '加载 Maven 录制失败');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  // 录制中时轮询状态。
  useEffect(() => {
    if (!recordings.some((r) => r.status === 'recording')) {
      return;
    }
    const timer = setInterval(() => void reload(), 2000);
    return () => clearInterval(timer);
  }, [recordings, reload]);

  const ready = recordings.filter((r) => r.status === 'ready');
  useEffect(() => {
    if (!recordingId && ready.length > 0) {
      setRecordingId(ready[0].id);
    }
  }, [ready, recordingId]);

  const readFile = (file: File | undefined, cb: (text: string) => void) => {
    if (!file) {
      return;
    }
    void file.text().then(cb).catch(() => setError('读取文件失败'));
  };

  const startRecording = async () => {
    setMessage('');
    setError('');
    if (!domain.trim()) {
      setError('目标域名不能为空');
      return;
    }
    if (mode === 'pom' && !pom.trim()) {
      setError('请上传或粘贴 POM');
      return;
    }
    if (mode === 'gavc' && !gavcs.trim()) {
      setError('请填写 GAVC 列表');
      return;
    }
    if (mode === 'gavc' && !repo.trim()) {
      setError('GAVC 模式需要填写仓库地址');
      return;
    }
    setBusy(true);
    try {
      const res2 = await api.createMavenRecording({
        name,
        domain,
        pom: mode === 'pom' ? pom : undefined,
        gavcs: mode === 'gavc' ? gavcs : undefined,
        repo: repo || undefined,
        credential_id: recordCredentialId || undefined,
      });
      setMessage(`录制任务已启动：${res2.id}`);
      await reload();
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '启动录制失败');
    } finally {
      setBusy(false);
    }
  };

  const importRecording = async () => {
    setMessage('');
    setError('');
    if (!importContent.trim()) {
      setError('请选择请求文件');
      return;
    }
    setBusy(true);
    try {
      const res2 = await api.importMavenRecording({
        name: importName,
        domain: domain.trim(),
        content: importContent,
      });
      setMessage(`请求文件已导入：${res2.id}`);
      setImportContent('');
      await reload();
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '导入请求文件失败');
    } finally {
      setBusy(false);
    }
  };

  const startTask = async () => {
    setMessage('');
    setError('');
    if (!recordingId) {
      setError('请选择录制文件');
      return;
    }
    setBusy(true);
    try {
      const res2 = await api.startMavenTask({
        name: taskName,
        recording_id: recordingId,
        target_concurrency: concurrency,
        ramp_seconds: rampSeconds,
        credential_id: credentialId || undefined,
      });
      setMessage(`Maven 压测任务已启动：${res2.id}`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '启动 Maven 压测失败');
    } finally {
      setBusy(false);
    }
  };

  const statusTone = (s: string) =>
    s === 'ready' ? 'ok' : s === 'failed' ? 'danger' : 'warn';

  return (
    <>
      <PageHeader
        title="Maven 压测"
        icon={<ToolIcon name="maven" size={28} colored />}
        actions={
          <button className="btn btn--secondary btn--sm" onClick={() => void reload()}>
            刷新
          </button>
        }
      />

      {message ? <Notice tone="ok">{message}</Notice> : null}
      {error ? <Notice tone="danger">{error}</Notice> : null}

      <div className="grid-sidebar">
        <Panel title="新建 Maven 录制">
          <Field label="名称">
            <input value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label="目标域名" hint="如 https://artifactory.example.com；多个仓库路径都会经 recorder 转发">
            <input value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="https://artifactory.example.com" />
          </Field>
          <Field label="录制凭据" hint="仅用于访问同一域名的 Artifactory；不写入录制文件">
            <select value={recordCredentialId} onChange={(e) => setRecordCredentialId(e.target.value)}>
              <option value="">（无）</option>
              {res.credentials.map((c) => (
                <option key={c.id} value={c.id}>{c.name} · {c.kind}</option>
              ))}
            </select>
          </Field>
          <Field label="录制方式">
            <select value={mode} onChange={(e) => setMode(e.target.value as 'pom' | 'gavc')}>
              <option value="pom">导入 POM</option>
              <option value="gavc">手写 GAVC 列表</option>
            </select>
          </Field>

          {mode === 'pom' ? (
            <Field label="POM 文件" hint="录制会执行 mvn dependency:go-offline，不执行 build">
              <input
                type="file"
                accept=".xml,.pom"
                onChange={(e) => readFile(e.target.files?.[0], setPom)}
              />
              <textarea
                value={pom}
                onChange={(e) => setPom(e.target.value)}
                placeholder={tr('或直接粘贴 pom.xml 内容')}
                rows={8}
                style={{ width: '100%', marginTop: 'var(--space-2)', fontFamily: 'var(--font-mono)' }}
              />
            </Field>
          ) : (
            <Field label="GAVC 列表" hint="每行 groupId:artifactId:version[:classifier[:type]]">
              <textarea
                value={gavcs}
                onChange={(e) => setGavcs(e.target.value)}
                rows={8}
                style={{ width: '100%', fontFamily: 'var(--font-mono)' }}
              />
            </Field>
          )}

          <Field label="默认仓库地址" hint="GAVC 必填；POM 没有声明 repository 时作为兜底">
            <input value={repo} onChange={(e) => setRepo(e.target.value)} placeholder="https://.../artifactory/libs-release" />
          </Field>

          <button className="btn btn--block" onClick={() => void startRecording()} disabled={busy}>
            {busy ? '处理中…' : '开始录制'}
          </button>
        </Panel>

        <div className="stack">
          <RunningTaskPanel kinds={['maven']} allowAdjustConcurrency rampSeconds={rampSeconds} />

          <Panel title="录制文件" flush>
            {loading ? (
              <p className="table__muted" style={{ padding: 'var(--space-4)' }}>加载中…</p>
            ) : recordings.length === 0 ? (
              <p className="table__muted" style={{ padding: 'var(--space-4)' }}>还没有录制文件。</p>
            ) : (
              <table className="table">
                <thead>
                  <tr>
                    <th>名称</th>
                    <th>状态</th>
                    <th className="num">请求数</th>
                    <th>域名</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {recordings.map((r) => (
                    <tr key={r.id}>
                      <td>
                        <div>{r.name || r.id}</div>
                        <div className="table__muted mono" style={{ fontSize: 'var(--text-xs)' }}>{r.id}</div>
                      </td>
                      <td>
                        <StatusBadge tone={statusTone(r.status)}>{r.status}</StatusBadge>
                        {r.error ? <div className="table__muted">{r.error}</div> : null}
                      </td>
                      <td className="num">{r.request_count}</td>
                      <td className="mono">{r.domain}</td>
                      <td>
                        <div className="row row--tight">
                          {r.status === 'ready' ? (
                            <a className="btn btn--secondary btn--sm" href={`/api/v1/maven/recordings/${r.id}/export`}>
                              下载
                            </a>
                          ) : null}
                          <button
                            className="btn btn--danger btn--sm"
                            onClick={async () => {
                              if (!(await confirmDialog({ title: '确认删除', message: `删除录制「${r.name || r.id}」？`, confirmText: '删除', tone: 'danger' }))) {
                                return;
                              }
                              void api.deleteMavenRecording(r.id).then(reload).catch((e) => {
                                setError(e instanceof ApiError ? e.message : '删除失败');
                              });
                            }}
                          >
                            删除
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </Panel>

          <Panel title="启动 Maven 压测">
            <Field label="录制文件">
              <select value={recordingId} onChange={(e) => setRecordingId(e.target.value)}>
                <option value="">（选择录制）</option>
                {ready.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name || r.id} · {r.request_count} 个请求
                  </option>
                ))}
              </select>
            </Field>
            <Field label="名称">
              <input value={taskName} onChange={(e) => setTaskName(e.target.value)} />
            </Field>
            <div className="form-grid">
              <Field label="目标并发">
                <NumberInput value={concurrency} min={1} onChange={setConcurrency} />
              </Field>
              <Field label="过渡时长(s)" hint="0 表示立即拉满">
                <NumberInput value={rampSeconds} min={0} onChange={setRampSeconds} />
              </Field>
            </div>
            <Field label="凭据" hint="回放时注入；录制文件本身不保存 Authorization">
              <select value={credentialId} onChange={(e) => setCredentialId(e.target.value)}>
                <option value="">（无）</option>
                {res.credentials.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name} · {c.masked}
                  </option>
                ))}
              </select>
            </Field>
            <button className="btn btn--block" onClick={() => void startTask()} disabled={busy || !recordingId || !!runningTask}>
              {busy ? '启动中…' : runningTask ? '任务运行中' : '启动 Maven 压测'}
            </button>
          </Panel>

          <Panel title="导入请求文件" subtitle="支持 LEAP 导出的 JSONL；也可从其它环境导入">
            <Field label="名称">
              <input value={importName} onChange={(e) => setImportName(e.target.value)} />
            </Field>
            <Field label="请求文件">
              <input
                type="file"
                accept=".jsonl,.json,.txt"
                onChange={(e) => readFile(e.target.files?.[0], setImportContent)}
              />
              <textarea
                value={importContent}
                onChange={(e) => setImportContent(e.target.value)}
                placeholder={tr('或粘贴 JSONL 内容')}
                rows={5}
                style={{ width: '100%', marginTop: 'var(--space-2)', fontFamily: 'var(--font-mono)' }}
              />
            </Field>
            <button className="btn btn--secondary btn--block" onClick={() => void importRecording()} disabled={busy}>
              导入请求文件
            </button>
          </Panel>
        </div>
      </div>
    </>
  );
}
