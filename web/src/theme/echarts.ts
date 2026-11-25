/**
 * ECharts 主题桥接层：从 CSS 变量读取图表配色。
 *
 * 为什么要桥接：ECharts 的 Canvas 渲染层读不到 CSS 变量，
 * 所以颜色必须由 JS 显式喂进 option。本模块是「CSS token → ECharts 颜色」的唯一入口，
 * 保证 UI 与图表永远同源：改 tokens.css 即可同时改变界面与图表。
 *
 * 读取时机：每次构造 option 时重新读取（getComputedStyle 有缓存，开销可忽略），
 * 因此主题切换后无需重建 ECharts 实例，只要重新 setOption 即可，无闪烁。
 */

/** ChartTheme 是图表用到的全部颜色。 */
export interface ChartTheme {
  /** 坐标轴标签文字色。 */
  text: string;
  /** 需要强调的文字（tooltip 标题、图例选中项）。 */
  textStrong: string;
  /** 更弱的文字（次要刻度）。 */
  muted: string;
  /** 卡片表面色（热力图单元格间隙用）。 */
  surface: string;
  /** 坐标轴轴线色。 */
  axisLine: string;
  /** 网格分隔线色。 */
  splitLine: string;
  /** tooltip 背景与边框。 */
  tooltipBg: string;
  tooltipBorder: string;
  /** 分类色板（多序列时按序取用）。 */
  series: string[];
  /** 上传堆积带色阶（由浅到深）。 */
  upBands: string[];
  /** 下载堆积带色阶（由浅到深）。 */
  downBands: string[];
  /** 语义色。 */
  accent: string;
  ok: string;
  warn: string;
  danger: string;
  info: string;
  upload: string;
  download: string;
}

/** TOKEN_NAMES 是需要从 CSS 变量读取的 token 名。 */
const TOKEN_NAMES = {
  text: '--chart-text',
  textStrong: '--chart-text-strong',
  muted: '--chart-muted',
  surface: '--bg-surface',
  axisLine: '--chart-axis-line',
  splitLine: '--chart-split-line',
  tooltipBg: '--chart-tooltip-bg',
  tooltipBorder: '--chart-tooltip-border',
  accent: '--accent',
  ok: '--ok',
  warn: '--warn',
  danger: '--danger',
  info: '--info',
  upload: '--upload',
  download: '--download',
} as const;

/**
 * readChartTheme 从根元素读取当前生效的图表配色。
 *
 * 依赖 tokens.css 中定义的 CSS 变量；变量缺失时回退到中性灰，避免出现 undefined 色值。
 */
export function readChartTheme(): ChartTheme {
  const cs = getComputedStyle(document.documentElement);
  const v = (name: string, fallback: string): string => {
    const value = cs.getPropertyValue(name).trim();
    return value === '' ? fallback : value;
  };

  const series = Array.from({ length: 8 }, (_, i) =>
    v(`--chart-series-${i + 1}`, '#4c8dff'),
  );
  const upBands = Array.from({ length: 6 }, (_, i) =>
    v(`--chart-band-up-${i + 1}`, '#ff8a2b'),
  );
  const downBands = Array.from({ length: 6 }, (_, i) =>
    v(`--chart-band-down-${i + 1}`, '#45bcdb'),
  );

  return {
    text: v(TOKEN_NAMES.text, '#9aa7b8'),
    textStrong: v(TOKEN_NAMES.textStrong, '#e6edf6'),
    muted: v(TOKEN_NAMES.muted, '#6b7688'),
    surface: v(TOKEN_NAMES.surface, '#121821'),
    axisLine: v(TOKEN_NAMES.axisLine, '#2a3543'),
    splitLine: v(TOKEN_NAMES.splitLine, '#1e2733'),
    tooltipBg: v(TOKEN_NAMES.tooltipBg, '#1b2431'),
    tooltipBorder: v(TOKEN_NAMES.tooltipBorder, '#3a4757'),
    series,
    upBands,
    downBands,
    accent: v(TOKEN_NAMES.accent, '#4c8dff'),
    ok: v(TOKEN_NAMES.ok, '#3fb950'),
    warn: v(TOKEN_NAMES.warn, '#d29922'),
    danger: v(TOKEN_NAMES.danger, '#f85149'),
    info: v(TOKEN_NAMES.info, '#58a6ff'),
    upload: v(TOKEN_NAMES.upload, '#f0883e'),
    download: v(TOKEN_NAMES.download, '#45bcdb'),
  };
}

/**
 * bandColor 取堆积带颜色。
 *
 * 同方向内相邻带靠明度区分，因此第 n 个 slave 取色阶第 n 格，超出则循环。
 */
export function bandColor(bands: string[], index: number): string {
  if (bands.length === 0) {
    return '#4c8dff';
  }
  return bands[index % bands.length];
}

/** seriesColor 取分类色板颜色。 */
export function seriesColor(theme: ChartTheme, index: number): string {
  return theme.series[index % theme.series.length];
}

/**
 * baseTooltip 返回统一的 tooltip 外观。
 *
 * extraCssText 用来压掉 ECharts 默认的白色背景/阴影，改用 token 里的表面色。
 */
export function baseTooltip(theme: ChartTheme): Record<string, unknown> {
  return {
    backgroundColor: theme.tooltipBg,
    borderColor: theme.tooltipBorder,
    borderWidth: 1,
    padding: [8, 12],
    textStyle: {
      color: theme.textStrong,
      fontSize: 12,
      fontFamily:
        '-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif',
    },
    extraCssText: 'box-shadow: 0 8px 28px rgba(0,0,0,.45); border-radius: 6px;',
  };
}

/**
 * baseGrid 返回统一的网格留白。
 *
 * containLabel: true —— 让 ECharts 依据**实际渲染出来的标签宽度**自动留出空间，
 * 而不是写死一个像素边距。写死边距在「4.52 Gbit/s」这类较长的标签下会被截断
 * （标签右对齐，越界部分直接被画布裁掉），这是实测踩过的坑。
 * 因此 left/right/top/bottom 只表示「最小留白」，实际边距由 ECharts 计算。
 */
export function baseGrid(overrides?: Record<string, unknown>): Record<string, unknown> {
  return {
    left: 8,
    right: 16,
    top: 8,
    bottom: 8,
    containLabel: true,
    ...overrides,
  };
}
