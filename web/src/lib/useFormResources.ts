/**
 * 表单数据加载 hook：凭据与目标节点。
 *
 * 凭据与目标在「并发压测 / 基线测试 / HTTP 拨测 / 凭据与目标」四个页面里都要用，
 * 抽成 hook 避免重复的加载/错误处理代码。
 */
import { useCallback, useEffect, useState } from 'react';

import { api, CredentialView, Target } from '../api/client';

/** FormResources 是表单可用的凭据与目标集合。 */
export interface FormResources {
  /** 凭据列表（只含掩码）。 */
  credentials: CredentialView[];
  /** 目标节点列表。 */
  targets: Target[];
  /** 重新加载。 */
  reload: () => Promise<void>;
  /** 加载错误。 */
  error: string;
  /** 是否正在加载。 */
  loading: boolean;
}

/** useFormResources 加载凭据与目标列表。 */
export function useFormResources(): FormResources {
  const [credentials, setCredentials] = useState<CredentialView[]>([]);
  const [targets, setTargets] = useState<Target[]>([]);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);

  const reload = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const [creds, tgts] = await Promise.all([api.credentials(), api.targets()]);
      setCredentials(creds);
      setTargets(tgts);
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载凭据与目标失败');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  return { credentials, targets, reload, error, loading };
}
