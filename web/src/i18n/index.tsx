/**
 * 轻量双语层。
 *
 * 页面里已经存在大量中文文案；这里以「中文原文」为 key 做运行时映射，
 * 不强制每个组件改成 t('key') 的形式。副作用只发生在 DOM 文本/可访问性
 * 属性上，不会改 input 的 value，也不会影响 React 状态。
 */
import {
  createContext,
  ReactNode,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';

import { EN } from './dict';

export type Lang = 'zh' | 'en';

const STORAGE_KEY = 'leap.lang';
const ATTRS = ['placeholder', 'title', 'aria-label', 'alt'] as const;

interface LanguageContextValue {
  lang: Lang;
  setLang: (next: Lang) => void;
  toggle: () => void;
}

const LanguageContext = createContext<LanguageContextValue | null>(null);

interface TextRecord {
  source: string;
  translated: string;
}

interface AttrRecord {
  source: string;
  translated: string;
}

const textRecords = new WeakMap<Text, TextRecord>();
const attrRecords = new WeakMap<Element, Map<string, AttrRecord>>();

function initialLang(): Lang {
  try {
    return localStorage.getItem(STORAGE_KEY) === 'en' ? 'en' : 'zh';
  } catch {
    return 'zh';
  }
}

function translateCore(source: string): string | null {
  const key = source.trim();
  if (!key) return null;
  return EN[key] ?? null;
}

function hasCJK(value: string): boolean {
  return /[\u3400-\u9fff]/.test(value);
}

function rewriteWithWhitespace(raw: string, core: string, replacement: string): string {
  const start = raw.indexOf(core);
  if (start < 0) return raw;
  return `${raw.slice(0, start)}${replacement}${raw.slice(start + core.length)}`;
}

const DYNAMIC_REPLACEMENTS: Array<[string, string]> = [
  ['通用上传', 'Generic upload'],
  ['启动 Npm 压测', 'Start Npm load test'],
  ['启动 Python 压测', 'Start Python load test'],
  ['启动 Docker 压测', 'Start Docker load test'],
  ['启动 Maven 压测', 'Start Maven load test'],
  ['批量删除', 'Bulk delete'],
  ['个请求', ' requests'],
  ['当前 ', 'Current '],
  ['引导码用于新 slave 首次接入；已接入的 slave 使用各自的专属 token，不受轮换影响。', 'The enrollment code is used when a new slave first connects; connected slaves use their own token and are unaffected by rotation.'],
  ['轮换后旧引导码立即失效。', 'The old enrollment code expires immediately after rotation.'],
  ['通用下载', 'Generic download'],
  ['通用混合', 'Generic mixed'],
  ['已尝试 ', 'Attempted '],
  ['完成成功 ', 'Completed OK '],
  ['已确认 ', 'Confirmed '],
  ['目标 ', 'Target '],
  ['失败 ', 'Failed '],
  ['尝试 ', 'Attempts '],
  ['超时 ', 'Timed out '],
  ['成功 ', 'Successful '],
  ['已用 ', 'Used '],
  ['缓存 ', 'Cached '],
  ['平均等待 ', 'Average wait '],
  ['IOPS：读 ', 'IOPS: read '],
  [' / 写 ', ' / write '],
  [' 次/秒', ' ops/s'],
  ['链路速率读自 ', 'Link speed read from '],
  ['缓存', 'Cached'],
  ['写', 'write'],
  ['；bond 接口回退为各 slave 速率之和。', '; bond falls back to the sum of slave rates.'],
  ['个节点', ' nodes'],
  ['个文件', ' files'],
  ['文件', 'file'],
];

function translateDynamic(raw: string): string | null {
  let out = raw;
  for (const [zh, en] of DYNAMIC_REPLACEMENTS) out = out.split(zh).join(en);
  return out === raw ? null : out;
}

function localizeTextNode(node: Text, lang: Lang): void {
  const raw = node.nodeValue ?? '';

  if (lang === 'zh') {
    const rec = textRecords.get(node);
    if (rec && raw === rec.translated) {
      node.nodeValue = rec.source;
      textRecords.delete(node);
    }
    return;
  }
  if (!hasCJK(raw)) return;

  const core = raw.trim();
  const hit = translateCore(raw);
  const next = hit
    ? rewriteWithWhitespace(raw, core, hit)
    : translateDynamic(raw);
  if (!next) return;
  if (next !== raw) {
    textRecords.set(node, { source: raw, translated: next });
    node.nodeValue = next;
  }
}

function localizeAttributes(el: Element, lang: Lang): void {
  const stored = attrRecords.get(el);
  for (const name of ATTRS) {
    const raw = el.getAttribute(name);
    if (raw == null) continue;

    if (lang === 'zh') {
      const rec = stored?.get(name);
      if (rec && raw === rec.translated) {
        el.setAttribute(name, rec.source);
        stored?.delete(name);
      }
      continue;
    }
    if (!hasCJK(raw)) continue;

    const core = raw.trim();
    const hit = translateCore(raw);
    if (!hit) continue;
    const next = rewriteWithWhitespace(raw, core, hit);
    if (next === raw) continue;
    let map = stored;
    if (!map) {
      map = new Map();
      attrRecords.set(el, map);
    }
    map.set(name, { source: raw, translated: next });
    el.setAttribute(name, next);
  }
}

function skipSubtree(el: Element): boolean {
  return Boolean(el.closest('[data-i18n-skip], script, style, textarea, pre, code'));
}

function localizeElement(el: Element, lang: Lang): void {
  if (skipSubtree(el)) return;

  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  let node = walker.nextNode();
  while (node) {
    const parent = node.parentElement;
    if (parent && !skipSubtree(parent)) localizeTextNode(node as Text, lang);
    node = walker.nextNode();
  }

  localizeAttributes(el, lang);
  el.querySelectorAll('*').forEach((child) => {
    if (!skipSubtree(child)) localizeAttributes(child, lang);
  });
}

function localizeTree(lang: Lang): void {
  if (typeof document === 'undefined' || !document.body) return;
  localizeElement(document.body, lang);
}

/** LanguageProvider 保存语言并同步 <html lang>。 */
export function LanguageProvider({ children }: { children: ReactNode }): JSX.Element {
  const [lang, setLangState] = useState<Lang>(initialLang);

  const setLang = (next: Lang) => {
    setLangState(next);
    try {
      localStorage.setItem(STORAGE_KEY, next);
    } catch {
      // 隐私模式下 localStorage 可能不可用；语言仍在本页生效。
    }
  };

  useEffect(() => {
    document.documentElement.lang = lang === 'en' ? 'en' : 'zh-CN';
  }, [lang]);

  const value = useMemo<LanguageContextValue>(
    () => ({
      lang,
      setLang,
      toggle: () => setLang(lang === 'en' ? 'zh' : 'en'),
    }),
    [lang],
  );

  return <LanguageContext.Provider value={value}>{children}</LanguageContext.Provider>;
}

/** useLanguage 读取当前语言与切换函数。 */
export function useLanguage(): LanguageContextValue {
  const ctx = useContext(LanguageContext);
  if (!ctx) throw new Error('useLanguage 必须在 LanguageProvider 内使用');
  return ctx;
}

/**
 * Localize 将已渲染的中文文案替换为英文（或还原）。
 *
 * 这是一个过渡层：新组件可以直接使用 useLanguage 的 t()，旧页面无需逐个改造。
 * MutationObserver 处理 SSE/异步页面后续渲染出来的文本。
 */
export function Localize(): null {
  const { lang } = useLanguage();
  const observerRef = useRef<MutationObserver | null>(null);

  useEffect(() => {
    localizeTree(lang);

    if (lang === 'zh') {
      observerRef.current?.disconnect();
      observerRef.current = null;
      return;
    }

    const root = document.body;
    if (!root) return;
    let scheduled = 0;
    let pending: MutationRecord[] = [];
    const apply = () => {
      scheduled = 0;
      const batch = pending;
      pending = [];
      observerRef.current?.disconnect();
      try {
        for (const m of batch) {
          if (m.type === 'characterData' && m.target.nodeType === Node.TEXT_NODE) {
            const parent = (m.target as Text).parentElement;
            if (parent && !skipSubtree(parent)) localizeTextNode(m.target as Text, 'en');
          } else if (m.type === 'attributes') {
            localizeAttributes(m.target as Element, 'en');
          } else if (m.type === 'childList') {
            for (const node of m.addedNodes) {
              if (node.nodeType === Node.TEXT_NODE) {
                const parent = (node as Text).parentElement;
                if (parent && !skipSubtree(parent)) localizeTextNode(node as Text, 'en');
              } else if (node.nodeType === Node.ELEMENT_NODE) {
                localizeElement(node as Element, 'en');
              }
            }
          }
        }
      } finally {
        observerRef.current?.observe(root, {
          subtree: true,
          childList: true,
          characterData: true,
          attributes: true,
          attributeFilter: [...ATTRS],
        });
      }
    };
    const schedule = () => {
      if (scheduled) return;
      scheduled = window.setTimeout(apply, 30);
    };

    const observer = new MutationObserver((records) => {
      pending.push(...records);
      schedule();
    });
    observerRef.current = observer;
    observer.observe(root, {
      subtree: true,
      childList: true,
      characterData: true,
      attributes: true,
      attributeFilter: [...ATTRS],
    });

    return () => {
      if (scheduled) window.clearTimeout(scheduled);
      observer.disconnect();
      if (observerRef.current === observer) observerRef.current = null;
    };
  }, [lang]);

  return null;
}

/** t 按当前语言查字典；组件里可用于新文案。 */
export function useTranslate(): (zh: string) => string {
  const { lang } = useLanguage();
  return (zh: string) => (lang === 'en' ? EN[zh] ?? zh : zh);
}
