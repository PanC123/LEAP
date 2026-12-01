/**
 * 脚本下发页：向 master 或指定/全部 slave 执行一段 shell 脚本。
 *
 * 不收集执行状态；脚本在目标机器上异步执行。仅管理员可用，执行前二次确认。
 */
import { useEffect, useState } from 'react';

import { api, ApiError, Slave } from '../api/client';
import { Field, Notice, PageHeader, Panel } from '../components/ui';
import { confirmDialog } from '../lib/confirm';
import { useAutoDismiss } from '../lib/useAutoDismiss';

/** Scripts 是脚本下发页。 */
export default function Scripts(): JSX.Element {
  const [slaves, setSlaves] = useState<Slave[]>([]);
  const [target, setTarget] = useState<'master' | 'all' | 'slave'>('slave');
  const [slaveId, setSlaveId] = useState('');
  const [script, setScript] = useState('#!/bin/sh\necho hello from LEAP\n');
  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api.slaves().then(setSlaves).catch(() => undefined);
  }, []);

  const trusted = slaves.filter((s) => s.state === 'trusted');
  useEffect(() => {
    if (!slaveId && trusted.length > 0) {
      setSlaveId(trusted[0].id);
    }
  }, [slaveId, trusted]);

  const submit = async () => {
    setMessage('');
    setError('');
    if (!script.trim()) {
      setError('脚本不能为空');
      return;
    }
    const targetLabel =
      target === 'master' ? 'master 本机' : target === 'all' ? '全部在线节点' : '指定 slave';
    if (!(await confirmDialog({ title: '确认下发', message: `确认向 ${targetLabel} 下发并执行该脚本？此操作不可撤销。`, confirmText: '下发', tone: 'danger' }))) {
      return;
    }
    setBusy(true);
    try {
      const res = await api.runScript({
        target,
        slave_id: target === 'slave' ? slaveId : undefined,
        script,
      });
      setMessage(`已下发：成功 ${res.sent} 个，跳过 ${res.skipped} 个，目标 ${res.total ?? res.sent + res.skipped} 个。`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '下发失败');
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <PageHeader title="脚本下发" />
      <div className="grid-sidebar">
        <Panel title="Shell 脚本">
          <Field label="目标">
            <select value={target} onChange={(e) => setTarget(e.target.value as typeof target)}>
              <option value="slave">指定 slave</option>
              <option value="all">全部可信 slave</option>
              <option value="master">master 本机</option>
            </select>
          </Field>
          {target === 'slave' ? (
            <Field label="slave">
              <select value={slaveId} onChange={(e) => setSlaveId(e.target.value)}>
                {trusted.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.name || s.hostname || s.id} · {s.role}
                  </option>
                ))}
              </select>
            </Field>
          ) : null}
          <Field label="脚本" hint="由 /bin/sh 执行；仅支持管理员操作，请确认脚本内容">
            <textarea
              value={script}
              onChange={(e) => setScript(e.target.value)}
              rows={16}
              spellCheck={false}
              style={{ width: '100%', fontFamily: 'var(--font-mono)' }}
            />
          </Field>
          <button className="btn btn--danger btn--block" onClick={() => void submit()} disabled={busy}>
            {busy ? '下发中…' : '确认下发并执行'}
          </button>
          {message ? <Notice tone="ok">{message}</Notice> : null}
          {error ? <Notice tone="danger">{error}</Notice> : null}
        </Panel>
        <Panel title="说明">
          <p className="field__hint">
            脚本只在目标机器上执行，不收集退出码或输出。请确认节点和脚本内容后再执行。
          </p>
        </Panel>
      </div>
    </>
  );
}
