/**
 * useRunningTask：轮询全局运行中任务（不区分场景类型）。
 *
 * 用途：slave 同一时刻只能执行一个任务，各测试页在「已有任务运行」时
 * 需要禁用启动按钮并给出提示，避免用户点下去后收到 409 或误以为能并行。
 */
import { useEffect, useState } from 'react';

import { ActiveTask, api } from '../api/client';

/** useRunningTask 返回当前全局运行中的任务（没有则为 null）。 */
export function useRunningTask(): ActiveTask | null {
  const [task, setTask] = useState<ActiveTask | null>(null);

  useEffect(() => {
    let cancelled = false;
    const load = async () => {
      try {
        const list = await api.activeTasks();
        if (!cancelled) {
          setTask(list[0] ?? null);
        }
      } catch {
        // 轮询失败保留上一次状态，不打断页面操作。
      }
    };
    void load();
    const timer = setInterval(() => void load(), 2000);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, []);

  return task;
}
