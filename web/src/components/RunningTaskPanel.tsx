/**
 * 运行中任务面板：所有测试类型页面共用的「我的任务」控制区。
 *
 * ## 为什么做成共用组件
 *
 * 之前的实现在 Concurrent 页写死，Probe/Baseline 页只有只读展示 ——
 * 结果是「拨测任务只能在并发压测页停止」。现在每个测试类型页面都有本组件，
 * 且**只显示自己类型的任务**（按 kind 过滤），不会串。
 *
 * ## 类型隔离
 *
 * 后端 `GET /tasks/active?kind=<kind>` 按场景类型过滤，前端不自己做猜测 ——
 * 类型判定只有一处实现，避免前后端口径不一致。
 */
import { useCallback, useEffect, useRef, useState } from 'react';

import { api, ApiError, ActiveTask } from '../api/client';
import { Notice, NumberInput, Panel, StatusBadge } from '../components/ui';
import { useAutoDismiss } from '../lib/useAutoDismiss';

/** RunningTaskPanelProps 是运行中任务面板属性。 */
export interface RunningTaskPanelProps {
  /**
   * 本页允许展示的任务类型集合。
   *
   * 并发压测页包含 generic_upload/download/mixed 三种；不能只按表单当前形态过滤，
   * 否则用户切走再回来（表单默认回到「纯上传」）就看不到正在跑的下载/混合任务。
   */
  kinds: string[];
  /** 是否允许调整目标并发（并发压测页开，拨测/基线关）。 */
  allowAdjustConcurrency?: boolean;
  /** 调整并发的默认过渡时长（秒）。 */
  rampSeconds?: number;
}

/** statusLabel 把任务状态转成中文。 */
function statusLabel(status: string): string {
  switch (status) {
    case 'running':
      return '运行中';
    case 'stopping':
      return '停止中';
    case 'stopped':
      return '已停止';
    default:
      return status;
  }
}

/**
 * RunningTaskPanel 渲染并控制「本页类型的运行中任务」。
 */
export function RunningTaskPanel(props: RunningTaskPanelProps): JSX.Element {
  const { kinds, allowAdjustConcurrency, rampSeconds = 0 } = props;
  const kindsKey = kinds.join(',');

  const [tasks, setTasks] = useState<ActiveTask[]>([]);
  // 每个任务一个独立的输入值：多个任务同时运行时不能共用同一个 state，
  // 否则第二个任务的输入框会显示第一个任务的目标并发（实测就是「显示错乱」）。
  const [adjust, setAdjust] = useState<Record<string, number>>({});
  const [error, setError] = useState('');
  const [message, setMessage] = useState('');
  useAutoDismiss(message, setMessage);

  // 记录上一次轮询仍在运行的任务，用于在任务从列表中消失时给出结束提示。
  // 不能只根据「当前列表为空」判断：页面首次打开时列表本来就可能为空。
  const knownRunning = useRef<Map<string, string>>(new Map());

  const reload = useCallback(async () => {
    try {
      const allowed = new Set(kindsKey.split(',').filter(Boolean));
      const all = await api.activeTasks();
      const next = all.filter((t) => allowed.has(t.kind));
      const nextRunning = next.filter((t) => t.status === 'running' || t.status === 'stopping');
      const nextIds = new Set(nextRunning.map((t) => t.id));
      const finished = [...knownRunning.current.entries()].filter(([id]) => !nextIds.has(id));
      if (finished.length > 0) {
        const label =
          finished.length === 1
            ? `任务「${finished[0][1]}」已结束`
            : `${finished.length} 个任务已结束`;
        setMessage(label);
        for (const [id] of finished) {
          knownRunning.current.delete(id);
        }
      }
      for (const t of nextRunning) {
        knownRunning.current.set(t.id, t.name || t.id);
      }
      setTasks(next);
      setError('');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '加载运行中任务失败');
    }
  }, [kindsKey]);

  // 首屏加载 + 轮询（2s 一次：足够看到状态变化，又不至于太频繁）。
  useEffect(() => {
    void reload();
    const timer = setInterval(() => void reload(), 2000);
    return () => clearInterval(timer);
  }, [reload]);

  const running = tasks.filter((t) => t.status === 'running' || t.status === 'stopping');

  /** adjustValue 返回某任务当前的调整输入值（未编辑时取目标并发）。 */
  const adjustValue = (task: ActiveTask): number =>
    adjust[task.id] ?? task.target_concurrency;

  const act = async (fn: () => Promise<unknown>, ok?: string) => {
    setError('');
    setMessage('');
    try {
      await fn();
      // 先给出“已请求”反馈，再刷新；若任务已经结束，reload 会把它替换成结束提示。
      if (ok) {
        setMessage(ok);
      }
      await reload();
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '操作失败');
    }
  };

  return (
    <Panel title="运行中的任务">
      {error ? <Notice tone="danger">{error}</Notice> : null}
      {message ? <Notice tone="ok">{message}</Notice> : null}

      {running.length === 0 ? (
        <p className="table__muted">暂无运行中的任务</p>
      ) : (
        running.map((task) => (
          <div className="running-task" key={task.id}>
            <div className="running-task__head">
              <span className="running-task__name">{task.name || task.id}</span>
              <StatusBadge tone={task.status === 'running' ? 'info' : 'warn'}>
                {statusLabel(task.status)}
              </StatusBadge>
              <span className="running-task__meta">目标并发 {task.target_concurrency}</span>
              {task.status !== 'running' ? (
                <span className="running-task__meta">
                  已确认 {task.confirmed}
                  {task.timed_out > 0 ? ` · 超时 ${task.timed_out}` : ''}
                </span>
              ) : null}
            </div>

            <div className="running-task__actions">
              {allowAdjustConcurrency && task.status === 'running' ? (
                <div className="running-task__adjust">
                  <span className="running-task__label">调整到</span>
                  <NumberInput
                    value={adjustValue(task)}
                    min={1}
                    onChange={(v) => setAdjust((prev) => ({ ...prev, [task.id]: v }))}
                  />
                  <button
                    className="btn btn--sm"
                    onClick={() => {
                      const target = adjustValue(task);
                      void act(
                        () => api.setConcurrency(task.id, target, rampSeconds),
                        `目标并发已调整为 ${target}`,
                      );
                    }}
                  >
                    应用
                  </button>
                </div>
              ) : null}
              <div className="btn-row">
                <button
                  className="btn btn--secondary btn--sm"
                  disabled={task.status !== 'running'}
                  onClick={() =>
                    act(() => api.stopTask(task.id), '已请求优雅停止（等待在途请求完成）')
                  }
                >
                  优雅停止
                </button>
                <button
                  className="btn btn--danger btn--sm"
                  disabled={task.status !== 'running'}
                  onClick={() => act(() => api.abortTask(task.id), '已强制中止')}
                >
                  强制中止
                </button>
              </div>
            </div>
          </div>
        ))
      )}
    </Panel>
  );
}
