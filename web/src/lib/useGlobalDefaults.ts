/**
 * 全局设置的读取 hook。
 *
 * 只有部分设置会被后端真正消费（见 internal/master/task.go 的 GetSetting 调用点）：
 *   - bandwidth_limit_bps  全局缺省标称带宽
 *   - report_interval_ms   上报间隔
 *   - stop_timeout_seconds 优雅停止等待上限
 *   - sample_retention_hours 采样保留时长
 *   - ramp_seconds         作为**新建任务时**的缺省过渡时长（后端不直接消费，
 *                          由前端取回后填进任务创建请求）
 *
 * 本 hook 只提供读取，不做缓存 —— 设置页改动后要能立刻反映到新建任务的表单。
 */
import { useCallback, useEffect, useState } from 'react';

import { api } from '../api/client';

/** GlobalDefaults 是新建任务时用到的全局缺省值。 */
export interface GlobalDefaults {
  /** 缺省过渡时长（秒）。 */
  rampSeconds: number;
}

/** useGlobalDefaults 读取全局设置里与新建任务相关的缺省值。 */
export function useGlobalDefaults(): GlobalDefaults {
  const [rampSeconds, setRampSeconds] = useState(30);

  const reload = useCallback(async () => {
    try {
      const s = await api.settings();
      const v = Number(s.ramp_seconds);
      setRampSeconds(Number.isFinite(v) && v >= 0 ? v : 30);
    } catch {
      // 读不到就用缺省值，不影响新建任务。
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  return { rampSeconds };
}
