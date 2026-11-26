/**
 * 主题状态：深色（默认）/ 浅色。
 *
 * 关键点：**图表配色从 CSS 变量派生**，因此主题切换必须等 DOM 上的
 * `data-theme` 属性生效之后再重新读取颜色，否则会读到上一套主题的值。
 * 这里用「版本号」保证读取时机正确：应用属性 → 递增版本 → 图表重建 option。
 */
import { createContext, ReactNode, useCallback, useContext, useEffect, useMemo, useState } from 'react';

import { ChartTheme, readChartTheme } from '../theme/echarts';

/** ThemeMode 是主题模式。 */
export type ThemeMode = 'dark' | 'light';

/**
 * STORAGE_KEY 是主题持久化的 localStorage 键。
 *
 * 使用 v2 键：旧版本可能把 light 写入 afb.theme，升级后如果继续读旧键，
 * 已访问过的用户仍会停留在浅色，无法实现「默认深色」。v2 让升级后的首次
 * 打开回到深色；用户之后主动切换仍会持久化在 v2 下。
 */
const STORAGE_KEY = 'afb.theme.v2';

/** ThemeContextValue 是主题上下文。 */
export interface ThemeContextValue {
  /** 当前主题。 */
  mode: ThemeMode;
  /** 切换主题。 */
  toggle: () => void;
  /** 当前生效的图表配色（随主题变化重建）。 */
  chartTheme: ChartTheme;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);

/** readStoredTheme 读取持久化的主题偏好。 */
function readStoredTheme(): ThemeMode {
  try {
    return localStorage.getItem(STORAGE_KEY) === 'light' ? 'light' : 'dark';
  } catch {
    return 'dark';
  }
}

/** ThemeProvider 提供主题上下文。 */
export function ThemeProvider(props: { children: ReactNode }): JSX.Element {
  const [mode, setMode] = useState<ThemeMode>(readStoredTheme);
  const [version, setVersion] = useState(0);

  // 应用主题到 <html>。属性变更后再触发一次版本递增，
  // 让依赖 chartTheme 的组件在「新样式已生效」的前提下重新读取颜色。
  useEffect(() => {
    document.documentElement.setAttribute('data-theme', mode);
    try {
      localStorage.setItem(STORAGE_KEY, mode);
    } catch {
      // 隐私模式下 localStorage 不可写：忽略，仅本次会话生效。
    }
    setVersion((v) => v + 1);
  }, [mode]);

  const toggle = useCallback(() => {
    setMode((m) => (m === 'dark' ? 'light' : 'dark'));
  }, []);

  const chartTheme = useMemo(
    // version 参与依赖：属性应用后强制重算。
    // eslint-disable-next-line react-hooks/exhaustive-deps
    () => readChartTheme(),
    [mode, version],
  );

  const value = useMemo<ThemeContextValue>(
    () => ({ mode, toggle, chartTheme }),
    [mode, toggle, chartTheme],
  );

  return <ThemeContext.Provider value={value}>{props.children}</ThemeContext.Provider>;
}

/** useTheme 访问主题上下文。 */
export function useTheme(): ThemeContextValue {
  const ctx = useContext(ThemeContext);
  if (!ctx) {
    throw new Error('useTheme 必须在 ThemeProvider 内使用');
  }
  return ctx;
}

/** useChartTheme 只关心图表配色（图表组件用，避免被无关状态牵连重渲染）。 */
export function useChartTheme(): ChartTheme {
  return useTheme().chartTheme;
}
