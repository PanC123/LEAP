/**
 * 凭据与目标页。
 *
 * 后端提供了完整的凭据与目标 CRUD（/api/v1/credentials、/api/v1/targets），
 * 但旧前端只在压测表单里读取它们、没有任何创建入口 —— 这一页补上这块缺口。
 *
 * 凭据是**只写**的：后端只返回掩码，密文无法读回（按设计，加密密钥由设备密钥派生）。
 */
import { useState } from 'react';

import { api, ApiError, CredentialView, Target, TargetTestResult } from '../api/client';
import { Column, DataTable, Field, Notice, PageHeader, Panel, StatusBadge } from '../components/ui';
import { formatTime } from '../lib/format';
import { useFormResources } from '../lib/useFormResources';
import { useAutoDismiss } from '../lib/useAutoDismiss';

/** Resources 是凭据与目标管理页。 */
export default function Resources(): JSX.Element {
  const res = useFormResources();

  const [credName, setCredName] = useState('');
  const [credKind, setCredKind] = useState('basic');
  const [credUser, setCredUser] = useState('');
  const [credSecret, setCredSecret] = useState('');

  const [tgtName, setTgtName] = useState('');
  const [tgtUrl, setTgtUrl] = useState('');
  const [tgtRepo, setTgtRepo] = useState('');
  const [tgtCred, setTgtCred] = useState('');

  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);
  const [error, setError] = useState('');
  // 目标连通性测试的结果（独立于保存流程）。
  const [testResult, setTestResult] = useState<TargetTestResult | null>(null);
  const [testing, setTesting] = useState(false);

  const act = async (fn: () => Promise<unknown>, ok: string) => {
    setMessage('');
    setError('');
    try {
      await fn();
      setMessage(ok);
      await res.reload();
      return true;
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '操作失败');
      return false;
    }
  };

  const saveCredential = async () => {
    const ok = await act(
      () =>
        api.saveCredential({
          name: credName,
          kind: credKind,
          username: credUser,
          secret: credSecret,
        }),
      '凭据已保存',
    );
    if (ok) {
      setCredName('');
      setCredUser('');
      setCredSecret('');
    }
  };

  const testTarget = async () => {
    setError('');
    setMessage('');
    setTestResult(null);
    setTesting(true);
    try {
      const r = await api.testTarget({
        base_url: tgtUrl.trim(),
        credential_id: tgtCred || undefined,
      });
      setTestResult(r);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '测试连接失败');
    } finally {
      setTesting(false);
    }
  };

  const saveTarget = async () => {
    const ok = await act(
      () =>
        api.saveTarget({
          name: tgtName,
          base_url: tgtUrl,
          repo_path: tgtRepo,
          credential_id: tgtCred || undefined,
        }),
      '目标已保存',
    );
    if (ok) {
      setTgtName('');
      setTgtUrl('');
      setTgtRepo('');
      setTgtCred('');
    }
  };

  const credColumns: Column<CredentialView>[] = [
    { key: 'name', title: '名称', render: (c) => c.name },
    {
      key: 'kind',
      title: '类型',
      render: (c) => <StatusBadge tone="neutral">{c.kind}</StatusBadge>,
    },
    { key: 'user', title: '用户名', render: (c) => c.username || <span className="table__muted">—</span> },
    { key: 'masked', title: '掩码', render: (c) => <span className="mono">{c.masked}</span> },
    {
      key: 'ops',
      title: '操作',
      render: (c) => (
        <button
          className="btn btn--danger btn--sm"
          onClick={() => void act(() => api.deleteCredential(c.id), '凭据已删除')}
        >
          删除
        </button>
      ),
    },
  ];

  const targetColumns: Column<Target>[] = [
    { key: 'name', title: '名称', render: (t) => t.name },
    { key: 'url', title: '地址', render: (t) => <span className="mono">{t.base_url}</span> },
    { key: 'repo', title: '仓库路径', render: (t) => t.repo_path || <span className="table__muted">—</span> },
    {
      key: 'cred',
      title: '凭据',
      render: (t) => {
        const c = res.credentials.find((x) => x.id === t.credential_id);
        return c ? c.name : <span className="table__muted">（无）</span>;
      },
    },
    { key: 'created', title: '创建时间', render: (t) => formatTime(t.created_at) },
    {
      key: 'ops',
      title: '操作',
      render: (t) => (
        <button
          className="btn btn--danger btn--sm"
          onClick={() => void act(() => api.deleteTarget(t.id), '目标已删除')}
        >
          删除
        </button>
      ),
    },
  ];

  return (
    <>
      <PageHeader title="凭据与目标" />

      {error ? <Notice tone="danger">{error}</Notice> : null}
      {message ? <Notice tone="ok">{message}</Notice> : null}
      {res.error ? <Notice tone="danger">{res.error}</Notice> : null}

      <div className="grid-2">
        <Panel title="凭据" subtitle="用于向 Artifactory 发起鉴权请求">
          <div className="row" style={{ alignItems: 'flex-start', gap: 'var(--space-4)' }}>
            <div style={{ flex: 1, minWidth: 220 }}>
              <Field label="名称">
                <input value={credName} placeholder="bench 账号" onChange={(e) => setCredName(e.target.value)} />
              </Field>
              <Field label="类型">
                <select value={credKind} onChange={(e) => setCredKind(e.target.value)}>
                  <option value="basic">basic（用户名 + 密码）</option>
                  <option value="apikey">apikey（API Key）</option>
                  <option value="token">token（令牌）</option>
                </select>
              </Field>
              {credKind === 'basic' ? (
                <Field label="用户名">
                  <input value={credUser} onChange={(e) => setCredUser(e.target.value)} />
                </Field>
              ) : null}
              <Field label="密钥" hint="保存后无法再读回，只能重新填写。">
                <input
                  type="password"
                  value={credSecret}
                  autoComplete="new-password"
                  onChange={(e) => setCredSecret(e.target.value)}
                />
              </Field>
              <button
                className="btn"
                onClick={saveCredential}
                disabled={!credName || !credSecret || (credKind === 'basic' && !credUser)}
              >
                保存凭据
              </button>
            </div>
          </div>

          <DataTable
            columns={credColumns}
            rows={res.credentials}
            rowKey={(c) => c.id}
            empty="尚未配置凭据。"
          />
        </Panel>

        <Panel title="目标节点" subtitle="Artifactory 地址 + 仓库路径">
          <div className="row" style={{ alignItems: 'flex-start', gap: 'var(--space-4)' }}>
            <div style={{ flex: 1, minWidth: 220 }}>
              <Field label="名称">
                <input value={tgtName} placeholder="本地 Artifactory" onChange={(e) => setTgtName(e.target.value)} />
              </Field>
              <Field
                label="地址"
                hint="不必带结尾的 /artifactory —— 保存时会自动去掉，压测时由后台补回。"
              >
                <input
                  className="input input--mono"
                  value={tgtUrl}
                  placeholder="http://artifactory.example.com:8081"
                  onChange={(e) => setTgtUrl(e.target.value)}
                />
              </Field>
              <Field label="仓库路径">
                <input value={tgtRepo} placeholder="bench-local" onChange={(e) => setTgtRepo(e.target.value)} />
              </Field>
              <Field label="凭据">
                <select value={tgtCred} onChange={(e) => setTgtCred(e.target.value)}>
                  <option value="">（无）</option>
                  {res.credentials.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </select>
              </Field>
              <div className="btn-row">
                <button
                  className="btn btn--secondary"
                  onClick={testTarget}
                  disabled={testing || !tgtUrl.trim()}
                >
                  {testing ? '测试中…' : '测试连接'}
                </button>
                <button className="btn" onClick={saveTarget} disabled={!tgtName || !tgtUrl}>
                  保存目标
                </button>
              </div>
              {testResult ? (
                <Notice tone={testResult.ok ? 'ok' : 'danger'}>
                  {testResult.ok
                    ? `连接正常：${testResult.url} → HTTP ${testResult.status}，耗时 ${testResult.elapsed_ms.toFixed(1)} ms`
                    : `连接失败：${testResult.error ?? `HTTP ${testResult.status ?? '-'}`}`}
                </Notice>
              ) : null}
            </div>
          </div>

          <DataTable
            columns={targetColumns}
            rows={res.targets}
            rowKey={(t) => t.id}
            empty="尚未配置目标。"
          />
        </Panel>
      </div>
    </>
  );
}
