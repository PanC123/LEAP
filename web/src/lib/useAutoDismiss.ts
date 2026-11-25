import { useEffect } from 'react';

/**
 * useAutoDismiss 在提示内容变为非空后，延迟若干毫秒自动清空。
 *
 * 只用于「操作已成功」这类瞬态提示；错误提示和页面上的静态说明不自动消失。
 */
export function useAutoDismiss(
  value: string,
  setValue: (next: string) => void,
  delay = 4000,
): void {
  useEffect(() => {
    if (!value) {
      return;
    }
    const timer = window.setTimeout(() => setValue(''), delay);
    return () => window.clearTimeout(timer);
  }, [value, setValue, delay]);
}
