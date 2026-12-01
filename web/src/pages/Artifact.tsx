import { useCallback, useEffect, useState } from 'react';
import { useParams } from 'react-router-dom';

import { api, ApiError, ArtifactRecording, ArtifactTool } from '../api/client';
import { Field, Notice, NumberInput, PageHeader, Panel, StatusBadge } from '../components/ui';
import { RunningTaskPanel } from '../components/RunningTaskPanel';
import { ToolIcon } from '../components/ToolIcon';
import { useFormResources } from '../lib/useFormResources';
import { useTranslate } from '../i18n';
import { useRunningTask } from '../lib/useRunningTask';
import { confirmDialog } from '../lib/confirm';
import { useAutoDismiss } from '../lib/useAutoDismiss';

interface ToolConfig {
  title: string;
  recordTitle: string;
  defaultRecordName: string;
  defaultTaskName: string;
  domainLabel: string;
  domainHint: string;
  domainPlaceholder: string;
  contentLabel: string;
  contentHint: string;
  contentPlaceholder: string;
  accept: string;
  sourceLabel?: string;
  sourceOptions?: { value: string; label: string }[];
}

const TOOLS: Record<ArtifactTool, ToolConfig> = {
  npm: {
    title: 'Npm 压测',
    recordTitle: '新建 Npm 依赖录制',
    defaultRecordName: 'Npm 依赖录制',
    defaultTaskName: 'Npm 压测',
    domainLabel: '目标 registry',
    domainHint: '可填 Artifactory npm 虚拟仓库地址；package-lock 已有完整 URL 时可留空',
    domainPlaceholder: 'https://artifactory.example.com/artifactory/api/npm/npm-virtual',
    contentLabel: '依赖文件',
    contentHint: '支持 package-lock.json；选择 package.json 时会先执行 npm install --package-lock-only',
    contentPlaceholder: '粘贴 package-lock.json 或 package.json 内容',
    accept: '.json',
    sourceLabel: '文件类型',
    sourceOptions: [
      { value: 'lock', label: 'package-lock.json' },
      { value: 'package', label: 'package.json（先解析依赖）' },
    ],
  },
  pip: {
    title: 'Python 压测',
    recordTitle: '新建 Python 依赖录制',
    defaultRecordName: 'Python 依赖录制',
    defaultTaskName: 'Python 压测',
    domainLabel: 'PyPI 索引地址',
    domainHint: '例如 Artifactory 的 api/pypi/pypi-virtual/simple；留空使用 pypi.org',
    domainPlaceholder: 'https://artifactory.example.com/artifactory/api/pypi/pypi-virtual/simple',
    contentLabel: 'requirements.txt',
    contentHint: '用 pip --dry-run --report 解析真实下载地址，不安装到 master',
    contentPlaceholder: '粘贴 requirements.txt 内容',
    accept: '.txt',
  },
  docker: {
    title: 'Docker 压测',
    recordTitle: '新建 Docker 镜像录制',
    defaultRecordName: 'Docker 镜像录制',
    defaultTaskName: 'Docker 压测',
    domainLabel: 'Registry 基础地址（可选）',
    domainHint: '填 Artifactory Docker registry 地址时，镜像列表只写 repository:tag；留空则镜像名自带 registry',
    domainPlaceholder: 'https://artifactory.example.com/artifactory/api/docker/docker-local',
    contentLabel: '镜像列表',
    contentHint: '每行一个镜像，如 nginx:1.25 或 registry.example.com/library/nginx:latest',
    contentPlaceholder: 'nginx:1.25\nalpine:3.20',
    accept: '.txt',
  },
};

function isTool(v: string | undefined): v is ArtifactTool {
  return v === 'npm' || v === 'pip' || v === 'docker';
}

/** Artifact 是 Npm/Python/Docker 三种制品压测的通用页面。 */
export default function Artifact(): JSX.Element {
  const params = useParams();
  const tool: ArtifactTool = isTool(params.tool) ? params.tool : 'npm';
  const cfg = TOOLS[tool];
  const res = useFormResources();
  const tr = useTranslate();
  const runningTask = useRunningTask();

  const [recordings, setRecordings] = useState<ArtifactRecording[]>([]);
  const [loading, setLoading] = useState(true);
  const [name, setName] = useState(cfg.defaultRecordName);
  const [domain, setDomain] = useState('');
  const [source, setSource] = useState('lock');
  const [content, setContent] = useState('');
  const [taskName, setTaskName] = useState(cfg.defaultTaskName);
  const [recordingId, setRecordingId] = useState('');
  const [concurrency, setConcurrency] = useState(10);
  const [rampSeconds, setRampSeconds] = useState(10);
  const [credentialId, setCredentialId] = useState('');
  const [recordingCredentialId, setRecordingCredentialId] = useState('');
  const [importName, setImportName] = useState('导入的制品请求');
  const [importContent, setImportContent] = useState('');
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const [error, setError] = useState('');
  useAutoDismiss(message, setMessage);

  const reload = useCallback(async () => {
    try {
      const rows = await api.artifactRecordings(tool);
      setRecordings(rows);
      setError('');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '加载录制失败');
    } finally {
      setLoading(false);
    }
  }, [tool]);

  useEffect(() => {
    setLoading(true);
    setRecordings([]);
    setName(cfg.defaultRecordName);
    setDomain('');
    setContent('');
    setSource(tool === 'npm' ? 'lock' : 'auto');
    setRecordingCredentialId('');
    setTaskName(cfg.defaultTaskName);
    setRecordingId('');
    setImportName('导入的制品请求');
    setImportContent('');
    void reload();
  }, [tool, cfg.defaultRecordName, cfg.defaultTaskName, reload]);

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
    if (!content.trim()) {
      setError(`请填写${cfg.contentLabel}`);
      return;
    }
    setBusy(true);
    try {
      const out = await api.createArtifactRecording(tool, {
        name,
        domain: domain.trim(),
        source: tool === 'npm' ? source : undefined,
        content,
      });
      setMessage(`录制任务已启动：${out.id}`);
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
      const out = await api.importArtifactRecording(tool, {
        name: importName,
        domain,
        content: importContent,
      });
      setMessage(`请求文件已导入：${out.id}`);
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
      const out = await api.startArtifactTask(tool, {
        name: taskName,
        recording_id: recordingId,
        target_concurrency: concurrency,
        ramp_seconds: rampSeconds,
        credential_id: credentialId || undefined,
      });
      setMessage(`${cfg.title}任务已启动：${out.id}`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '启动压测失败');
    } finally {
      setBusy(false);
    }
  };

  const statusTone = (s: string) => (s === 'ready' ? 'ok' : s === 'failed' ? 'danger' : 'warn');

  return (
    <>
      <PageHeader
        title={cfg.title}
        icon={<ToolIcon name={tool} size={28} colored />}
        actions={
          <button className="btn btn--secondary btn--sm" onClick={() => void reload()}>
            刷新
          </button>
        }
      />
      {message ? <Notice tone="ok">{message}</Notice> : null}
      {error ? <Notice tone="danger">{error}</Notice> : null}

      <div className="grid-sidebar">
        <Panel title={cfg.recordTitle}>
          <Field label="名称">
            <input value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label={cfg.domainLabel} hint={cfg.domainHint}>
            <input value={domain} onChange={(e) => setDomain(e.target.value)} placeholder={cfg.domainPlaceholder} />
          </Field>
          <Field label="录制凭据" hint="用于访问需要认证的 Artifactory；仅注入录制目标同 host，不写入录制文件">
            <select value={recordingCredentialId} onChange={(e) => setRecordingCredentialId(e.target.value)}>
              <option value="">（无）</option>
              {res.credentials.map((c) => (
                <option key={c.id} value={c.id}>{c.name}</option>
              ))}
            </select>
          </Field>
          {cfg.sourceOptions ? (
            <Field label={cfg.sourceLabel ?? '类型'}>
              <select value={source} onChange={(e) => setSource(e.target.value)}>
                {cfg.sourceOptions.map((o) => (
                  <option key={o.value} value={o.value}>{o.label}</option>
                ))}
              </select>
            </Field>
          ) : null}
          <Field label={cfg.contentLabel} hint={cfg.contentHint}>
            <input type="file" accept={cfg.accept} onChange={(e) => readFile(e.target.files?.[0], setContent)} />
            <textarea
              value={content}
              onChange={(e) => setContent(e.target.value)}
              placeholder={tr(cfg.contentPlaceholder)}
              rows={9}
              style={{ width: '100%', marginTop: 'var(--space-2)', fontFamily: 'var(--font-mono)' }}
            />
          </Field>
          <button className="btn btn--block" onClick={() => void startRecording()} disabled={busy}>
            {busy ? '处理中…' : '开始录制'}
          </button>
        </Panel>

        <div className="stack">
          <RunningTaskPanel kinds={[tool]} allowAdjustConcurrency rampSeconds={rampSeconds} />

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
                    <th>目标</th>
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
                      <td className="mono">{r.domain || '—'}</td>
                      <td>
                        <div className="row row--tight">
                          {r.status === 'ready' ? (
                            <a
                              className="btn btn--secondary btn--sm"
                              href={`/api/v1/artifacts/${tool}/recordings/${r.id}/export`}
                            >
                              下载
                            </a>
                          ) : null}
                          <button
                            className="btn btn--danger btn--sm"
                            onClick={async () => {
                              if (!(await confirmDialog({ title: '确认删除', message: `删除录制「${r.name || r.id}」？`, confirmText: '删除', tone: 'danger' }))) {
                                return;
                              }
                              void api.deleteArtifactRecording(tool, r.id).then(reload).catch((e) => {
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

          <Panel title={`启动 ${cfg.title}`}>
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
            <Field label="凭据" hint="回放时注入；录制文件不保存 Authorization">
              <select value={credentialId} onChange={(e) => setCredentialId(e.target.value)}>
                <option value="">（无）</option>
                {res.credentials.map((c) => (
                  <option key={c.id} value={c.id}>{c.name} · {c.masked}</option>
                ))}
              </select>
            </Field>
            <button className="btn btn--block" onClick={() => void startTask()} disabled={busy || !recordingId || !!runningTask}>
              {busy ? '启动中…' : runningTask ? '任务运行中' : `启动 ${cfg.title}`}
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
