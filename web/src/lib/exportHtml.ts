/**
 * 一键导出当前页面为单文件 HTML。
 *
 * 设计取舍：
 *   - 页面结构直接克隆当前 DOM，因此导出页的布局、表格、侧边栏与当前页面一致；
 *   - CSS、logo 图片、ECharts 运行时全部内联，导出的文件离线可打开；
 *   - 图表不导出 canvas 像素，而是用 ECharts 的 getOption() 取回数据和配置，
 *     在导出页重新 init。这样 tooltip / legend 等交互仍然可用。
 *
 * 注意：ECharts option 里的 formatter 是闭包函数，JSON 化会丢失；导出脚本会
 * 根据轴单位和序列 unit 补一个通用 formatter，保证数值仍按 ms / % / bit/s
 * 等口径展示。复杂自定义 formatter 不会原样保留。
 */
import { echarts } from '../components/Chart';

interface ExportedChart {
  option: Record<string, unknown>;
}

interface ExportOptions {
  /** 下载文件名（不含 .html）。 */
  filename?: string;
}

/** CHART_ATTR 用于在克隆 DOM 中定位图表容器。 */
const CHART_ATTR = 'data-export-chart';

/**
 * sanitizeOption 把 ECharts option 转为可 JSON 序列化的对象。
 *
 * 函数（formatter、max 回调等）无法安全序列化：它们可能捕获组件闭包。
 * 这里直接丢弃，导出脚本会补通用 axis / tooltip formatter。
 */
function sanitizeOption(value: unknown, seen: WeakSet<object> = new WeakSet()): unknown {
  if (typeof value === 'function') {
    return undefined;
  }
  if (value === null || typeof value !== 'object') {
    return value;
  }
  if (value instanceof Date) {
    return value.toISOString();
  }
  if (seen.has(value as object)) {
    return undefined;
  }
  seen.add(value as object);
  if (Array.isArray(value)) {
    return value
      .map((item) => sanitizeOption(item, seen))
      .filter((item) => item !== undefined);
  }
  const out: Record<string, unknown> = {};
  for (const [key, item] of Object.entries(value as Record<string, unknown>)) {
    const next = sanitizeOption(item, seen);
    if (next !== undefined) {
      out[key] = next;
    }
  }
  return out;
}

/** fetchText 读取同源文本资源。 */
async function fetchText(url: string): Promise<string> {
  const res = await fetch(url, { credentials: 'same-origin', cache: 'no-store' });
  if (!res.ok) {
    throw new Error(`读取 ${url} 失败：HTTP ${res.status}`);
  }
  return res.text();
}

/** blobToDataURL 把二进制资源转成 data URL。 */
function blobToDataURL(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = () => reject(reader.error ?? new Error('读取图片失败'));
    reader.readAsDataURL(blob);
  });
}

/** inlineImages 把导出根节点里的同源图片内联成 data URL。 */
async function inlineImages(root: HTMLElement): Promise<void> {
  const images = Array.from(root.querySelectorAll<HTMLImageElement>('img[src]'));
  await Promise.all(
    images.map(async (img) => {
      const src = img.getAttribute('src');
      if (!src || src.startsWith('data:')) {
        return;
      }
      try {
        const url = new URL(src, window.location.href);
        if (url.origin !== window.location.origin) {
          return;
        }
        const res = await fetch(url.href, { credentials: 'same-origin' });
        if (!res.ok) {
          return;
        }
        img.setAttribute('src', await blobToDataURL(await res.blob()));
      } catch {
        // 图片内联失败不影响整页导出；保留原 src，联网打开时仍可显示。
      }
    }),
  );
}

/** stripTableActions 去掉列表里的勾选/操作列，导出件保持只读。 */
function stripTableActions(root: HTMLElement): void {
  root.querySelectorAll('table').forEach((table) => {
    const headers = Array.from(table.querySelectorAll('thead th'));
    if (headers.length === 0) {
      return;
    }
    const drop = new Set<number>();
    headers.forEach((th, index) => {
      const text = (th.textContent ?? '').trim();
      if (th.querySelector('input[type="checkbox"]') || text === '操作' || /^Actions?$/i.test(text)) {
        drop.add(index);
      }
    });
    if (drop.size === 0) {
      return;
    }
    table.querySelectorAll('tr').forEach((tr) => {
      Array.from(tr.children).forEach((cell, index) => {
        if (drop.has(index)) {
          cell.remove();
        }
      });
    });
  });
}

/** collectCss 读取当前页面的样式表并合并。 */
async function collectCss(): Promise<string> {
  const links = Array.from(document.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]'));
  const parts: string[] = [];
  for (const link of links) {
    try {
      parts.push(await fetchText(link.href));
    } catch {
      // 单个样式读取失败时继续；至少保留其它样式。
    }
  }
  return parts.join('\n');
}

/** chartRuntime 返回导出页里的 ECharts 初始化脚本（不含 ECharts 本体）。 */
function chartRuntime(charts: ExportedChart[]): string {
  const data = JSON.stringify(charts).replace(/</g, '\\u003c');
  return `(function () {
  var charts = ${data};
  if (!charts.length) return;
  function number(value, digits) {
    return Number(value).toLocaleString('zh-CN', { maximumFractionDigits: digits });
  }
  function human(value, unit) {
    if (value === null || value === undefined || !isFinite(Number(value))) return '-';
    var n = Number(value);
    var u = String(unit || '').trim().toLowerCase();
    if (u === '%') return n.toFixed(2) + '%';
    if (u === 'ms') {
      if (n >= 1000) return (n / 1000).toFixed(2) + ' s';
      if (n >= 100) return n.toFixed(0) + ' ms';
      return n.toFixed(1) + ' ms';
    }
    if (u.indexOf('bit/s') >= 0 || u.indexOf('bits') >= 0) {
      var abs = Math.abs(n);
      if (abs >= 1e9) return (n / 1e9).toFixed(2) + ' Gbit/s';
      if (abs >= 1e6) return (n / 1e6).toFixed(1) + ' Mbit/s';
      if (abs >= 1e3) return (n / 1e3).toFixed(1) + ' Kbit/s';
      return n.toFixed(0) + ' bit/s';
    }
    if (Number.isInteger(n)) return number(n, 0);
    return number(n, 2);
  }
  function applyFormat(option) {
    var series = Array.isArray(option.series) ? option.series : [];
    var axes = Array.isArray(option.yAxis) ? option.yAxis : (option.yAxis ? [option.yAxis] : []);
    axes.forEach(function (axis, axisIndex) {
      if (!axis || axis.type === 'category' || axis.type === 'time') return;
      var axisSeries = series.filter(function (s) { return (s.yAxisIndex || 0) === axisIndex; });
      var unit = axis.name || (axisSeries[0] && axisSeries[0].unit) || (series[0] && series[0].unit) || '';
      axis.axisLabel = axis.axisLabel || {};
      if (typeof axis.axisLabel.formatter !== 'string') {
        axis.axisLabel.formatter = function (value) { return human(value, unit); };
      }
    });
    if (option.tooltip && option.tooltip.trigger === 'axis' && typeof option.tooltip.formatter !== 'string') {
      option.tooltip.formatter = function (params) {
        var list = Array.isArray(params) ? params : [params];
        if (!list.length) return '';
        var head = list[0].axisValueLabel || list[0].name || '';
        var rows = list.map(function (p) {
          var raw = Array.isArray(p.value) ? p.value[p.value.length - 1] : p.value;
          var s = series[p.seriesIndex] || {};
          var unit = s.unit || '';
          return '<div style="display:flex;align-items:center;gap:6px;line-height:1.7">' +
            (p.marker || '') + '<span>' + String(p.seriesName || '') + '</span>' +
            '<b style="margin-left:auto">' + human(raw, unit) + '</b></div>';
        });
        return '<div style="margin-bottom:6px;color:#94a3b8;font-size:11px">' + head + '</div>' + rows.join('');
      };
    }
  }
  function init() {
    if (!window.echarts) {
      document.body.insertAdjacentHTML('afterbegin', '<div style="padding:16px;color:#f87171">ECharts 运行时未加载</div>');
      return;
    }
    var nodes = document.querySelectorAll('[data-export-chart]');
    var instances = [];
    nodes.forEach(function (el) {
      var idx = Number(el.getAttribute('data-export-chart'));
      var item = charts[idx];
      if (!item) return;
      var option = item.option;
      applyFormat(option);
      var chart = window.echarts.init(el, null, { renderer: 'canvas' });
      chart.setOption(option, true);
      instances.push(chart);
    });
    window.addEventListener('resize', function () {
      instances.forEach(function (chart) { chart.resize(); });
    });
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();`;
}

/** exportCurrentPage 导出当前页面并触发下载。 */
export async function exportCurrentPage(options: ExportOptions = {}): Promise<string> {
  // 让 React/ECharts 完成当前帧，避免把“正在加载”的图表容器导出。
  await new Promise<void>((resolve) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
  });

  const root = document.documentElement.cloneNode(true) as HTMLElement;
  root.querySelectorAll('script, link').forEach((node) => node.remove());
  // 导出是只读报告：去掉应用导航（左侧栏目 + 顶部工具条）、确认弹窗和导出按钮。
  root.querySelectorAll('.sidebar, .topbar, .page-header__actions, .confirm-backdrop, [data-export-transient]').forEach((node) => node.remove());

  stripTableActions(root);

  const charts: ExportedChart[] = [];
  const originals = Array.from(document.querySelectorAll<HTMLElement>('.chart'));
  // 克隆树里的节点顺序与原 DOM 一致；不能用原节点上的属性去 clone 中查找。
  const clonedCharts = Array.from(root.querySelectorAll<HTMLElement>('.chart'));
  originals.forEach((host, index) => {
    const instance = echarts.getInstanceByDom(host);
    const cloned = clonedCharts[index];
    if (!instance || !cloned) {
      return;
    }
    const option = sanitizeOption(instance.getOption()) as Record<string, unknown> | undefined;
    if (!option) {
      return;
    }
    const height = Math.max(host.clientHeight, 180);
    cloned.replaceChildren();
    cloned.removeAttribute('_echarts_instance_');
    cloned.setAttribute(CHART_ATTR, String(charts.length));
    cloned.style.height = `${height}px`;
    cloned.style.width = '100%';
    charts.push({ option });
  });

  const css = await collectCss();
  await inlineImages(root);

  const inlineCss = document.createElement('style');
  inlineCss.textContent = `${css}
html, body { height: auto; min-height: 100%; overflow: auto; }
body { background: var(--bg); }
.shell { grid-template-columns: minmax(0, 1fr); height: auto; min-height: 100%; overflow: visible; }
.main { overflow: visible; }
.content { overflow: visible; }
`;
  root.querySelector('head')?.appendChild(inlineCss);

  if (charts.length > 0) {
    const runtime = await fetchText('/echarts.min.js');
    const runtimeScript = document.createElement('script');
    runtimeScript.textContent = runtime.replace(/<\/script/gi, '<\\/script');
    root.querySelector('head')?.appendChild(runtimeScript);
    const boot = document.createElement('script');
    boot.textContent = chartRuntime(charts);
    root.querySelector('body')?.appendChild(boot);
  }

  const title = document.title?.trim() || 'LEAP';
  const filenameBase =
    options.filename?.trim() ||
    `${title}-${new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)}`;
  const blob = new Blob([`<!DOCTYPE html>\n${root.outerHTML}`], { type: 'text/html;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = `${filenameBase.replace(/[\\/:*?"<>|]/g, '-')}.html`;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 2000);
  return anchor.download;
}
