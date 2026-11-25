/**
 * 基线测试页：并发固定 1、逐目标串行、循环 N 次。
 *
 * 语义（设计共识 §7）：基线是「一次测试 = 一个任务」的特殊形态，
 * 用于横向对比不同节点（LB vs 各单点）的响应时间。
 */
import { useState } from 'react';

import { api, ApiError } from '../api/client';
import { Field, Notice, NumberInput, PageHeader, Panel } from '../components/ui';
import { RunningTaskPanel } from '../components/RunningTaskPanel';
import { useFormResources } from '../lib/useFormResources';
import { useRunningTask } from '../lib/useRunningTask';
import { useAutoDismiss } from '../lib/useAutoDismiss';

/** BaselineTargetInput 是一个基线目标。 */
interface BaselineTargetInput {
  name: string;
  url: string;
  repo: string;
  /** 已保存目标的 ID（为空表示手工填写）。 */
  targetId: string;
  /** 已保存目标自带的凭据 ID；为空时使用任务级凭据。 */
  credentialId: string;
  /** 该目标专属的请求头（如各节点用不同账号时的 Authorization）。 */
  header: Record<string, string>;
}

/** savedTargetURL 把目标存储地址还原成完整的 Artifactory URL（补 /artifactory）。 */
function savedTargetURL(baseUrl: string): string {
  const base = baseUrl.trim().replace(/\/+$/, '');
  if (base === '') {
    return '';
  }
  return /\/artifactory$/i.test(base) ? base : `${base}/artifactory`;
}

/** Baseline 是基线测试页。 */
export default function Baseline(): JSX.Element {
    const res = useFormResources();
  const runningTask = useRunningTask();
  const [name, setName] = useState('基线测试');
  const [credentialId, setCredentialId] = useState('');
  const [targets, setTargets] = useState<BaselineTargetInput[]>([
    { name: 'LB', url: '', repo: 'bench-local', targetId: '', credentialId: '', header: {} },
  ]);
  const [iterations, setIterations] = useState(3);
  const [fileSize, setFileSize] = useState(10);
  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  const update = (idx: number, key: 'name' | 'url' | 'repo', value: string) => {
    setTargets((prev) =>
      prev.map((t, i) => {
        if (i !== idx) {
          return t;
        }
        // 手工改 URL/仓库时脱离「已保存目标」，否则后端仍会按 target_id 覆盖。
        const manual = key === 'url' || key === 'repo' ? { targetId: '' } : {};
        return { ...t, [key]: value, ...manual };
      }),
    );
  };

  /** selectSavedTarget 用已保存目标填充当前行；URL 补回 /artifactory 以便展示。 */
  const selectSavedTarget = (idx: number, targetId: string) => {
    const tgt = res.targets.find((x) => x.id === targetId);
    setTargets((prev) =>
      prev.map((t, i) => {
        if (i !== idx) {
          return t;
        }
        if (!tgt) {
          return { ...t, targetId: '', credentialId: '' };
        }
        return {
          ...t,
          targetId: tgt.id,
          name: tgt.name,
          url: savedTargetURL(tgt.base_url),
          repo: tgt.repo_path,
          credentialId: tgt.credential_id,
        };
      }),
    );
  };

  const submit = async () => {
    setMessage('');
    setError('');
    setBusy(true);
    try {
      const res2 = await api.createBaselineTask({
        name,
        credential_id: credentialId || undefined,
        targets: targets
          .filter((t) => t.url.trim() !== '')
          .map((t) => ({
            name: t.name,
            url: t.url,
            repo: t.repo || undefined,
            target_id: t.targetId || undefined,
            credential_id: t.credentialId || undefined,
            // 只有填了请求头的目标才带 header（空对象没有意义，且会覆盖后端默认）。
            ...(Object.keys(t.header).length > 0 ? { header: t.header } : {}),
          })),
        iterations,
        file_size: Math.round(fileSize * 1024 * 1024),
        ramp_seconds: 0,
      });
      setMessage(`基线任务已启动：${res2.id}`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '创建任务失败');
    } finally {
      setBusy(false);
    }
  };

  const valid = targets.some((t) => t.url.trim() !== '');

  return (
    <>
      <PageHeader title="基线测试" />

      <div className="grid-sidebar">
        <Panel title="新建基线任务">
          <Field label="名称">
            <input value={name} onChange={(e) => setName(e.target.value)} />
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

          <Field label="目标列表">
            {targets.map((t, idx) => (
              <div key={idx} style={{ marginBottom: 'var(--space-3)' }}>
                <div className="row row--tight" style={{ marginBottom: 'var(--space-2)' }}>
                  <select
                    value={t.targetId}
                    style={{ flex: 1 }}
                    onChange={(e) => selectSavedTarget(idx, e.target.value)}
                    title="从「凭据与目标」页已保存的目标中选择"
                  >
                    <option value="">（手工填写目标）</option>
                    {res.targets.map((tg) => (
                      <option key={tg.id} value={tg.id}>
                        {tg.name} · {tg.base_url}
                      </option>
                    ))}
                  </select>
                  <button
                    className="btn btn--ghost btn--sm"
                    onClick={() => setTargets((prev) => prev.filter((_, i) => i !== idx))}
                    disabled={targets.length <= 1}
                  >
                    删除
                  </button>
                </div>
                <div className="row row--tight" style={{ marginBottom: 'var(--space-2)' }}>
                  <input
                    value={t.name}
                    placeholder="名称"
                    style={{ maxWidth: 140 }}
                    onChange={(e) => update(idx, 'name', e.target.value)}
                  />
                  <input
                    value={t.repo}
                    placeholder="仓库路径"
                    style={{ maxWidth: 160 }}
                    onChange={(e) => update(idx, 'repo', e.target.value)}
                  />
                </div>
                <input
                  value={t.url}
                  placeholder="http://artifactory:8081/artifactory/bench-local"
                  onChange={(e) => update(idx, 'url', e.target.value)}
                />
                {t.credentialId ? (
                  <div className="field__hint" style={{ marginTop: 'var(--space-1)' }}>
                    使用目标凭据：
                    {res.credentials.find((c) => c.id === t.credentialId)?.name ?? '已保存凭据'}
                  </div>
                ) : null}
                {/* 各节点用不同账号的场景：给单个目标挂专属请求头。 */}
                <div className="row row--tight" style={{ marginTop: 'var(--space-2)' }}>
                  <input
                    value={t.header['Authorization'] ?? ''}
                    placeholder="Authorization（可选）"
                    style={{ flex: 1 }}
                    onChange={(e) => {
                      const v = e.target.value;
                      setTargets((prev) =>
                        prev.map((x, i) => {
                          if (i !== idx) {
                            return x;
                          }
                          const header = { ...x.header };
                          if (v === '') {
                            delete header.Authorization;
                          } else {
                            header.Authorization = v;
                          }
                          return { ...x, header };
                        }),
                      );
                    }}
                  />
                </div>
              </div>
            ))}
            <button
              className="btn btn--secondary btn--sm"
              onClick={() =>
                setTargets((prev) => [
                  ...prev,
                  { name: '', url: '', repo: '', targetId: '', credentialId: '', header: {} },
                ])
              }
            >
              添加目标
            </button>
          </Field>

          <div className="form-grid">
            <Field label="循环次数">
              <NumberInput value={iterations} min={1} onChange={setIterations} />
            </Field>
            <Field label="文件大小(MiB)">
              <NumberInput value={fileSize} min={1} onChange={setFileSize} />
            </Field>
          </div>

          {runningTask ? (
            <Notice tone="info">
              当前任务运行中：{runningTask.name || runningTask.id}。启动按钮已禁用，可在右侧停止后重新启动。
            </Notice>
          ) : null}

          <button className="btn btn--block" onClick={submit} disabled={busy || !valid || !!runningTask}>
            {busy ? '启动中…' : runningTask ? '任务运行中' : '启动基线'}
          </button>

          {message ? <Notice tone="ok">{message}</Notice> : null}
          {error ? <Notice tone="danger">{error}</Notice> : null}
        </Panel>

        <div className="stack">
          <RunningTaskPanel kinds={['baseline']} />

          {credentialId === '' &&
          targets.every((t) => !t.credentialId && !t.header.Authorization) ? (
            <Notice tone="warn">
              未选择凭据且目标需要鉴权时，任务会因 401/403 无限重试而无法收敛。
            </Notice>
          ) : null}
        </div>
      </div>
    </>
  );
}
