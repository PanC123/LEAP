/**
 * 带宽双向堆积图的 option 构造器（纯函数，无 JSX、无副作用）。
 *
 * 之所以从组件里抽出来：图表配置是「语义」所在，值得被独立断言。
 * scripts/verify-charts.mjs 用 ECharts 的 SSR 模式直接渲染本函数产出的
 * option，再从 SVG 路径反推每条带的数值区间，从而在像素层面证明：
 *   - 上传带在 0 轴上方、下载带在 0 轴下方；
 *   - 同方向内多 slave 正确堆叠（up1 在 up2 之下、dn1 在 dn2 之上）；
 *   - 0 轴位于绘图区正中。
 */
import { EChartsOption } from '../components/Chart';
import { baseGrid, baseTooltip, bandColor, ChartTheme } from '../theme/echarts';

/** BandwidthSlice 是一个 slave 的带宽序列。 */
export interface BandwidthSlice {
  /** slave 标识（内部键）。 */
  id: string;
  /**
   * 展示名称（自定义名 > 主机名 > id）。
   *
   * 图例与 tooltip 显示它，而不是 id —— id 是内部标识，对用户没有信息量。
   */
  label?: string;
  /** 上传速率序列（bit/s，正值）。 */
  up: number[];
  /** 下载速率序列（bit/s，正值；绘图时取负）。 */
  down: number[];
}

/** BandwidthChartData 是带宽图的输入数据。 */
export interface BandwidthChartData {
  /** 时间轴（epoch 毫秒）。 */
  ts: number[];
  /** 各 slave 的带宽序列。 */
  slices: BandwidthSlice[];
  /** 固定时间轴范围（epoch ms）。 */
  xMin?: number;
  xMax?: number;
}

/**
 * formatRateLabel 把速率格式化为带单位的短标签（Y 轴与 tooltip 共用）。
 *
 * 单位是 **bit/s** —— 后端所有 `_bps` 字段已统一到该口径
 * （与带宽上限同量纲，可直接比较）。
 */
export function formatRateLabel(bitsPerSec: number): string {
  const abs = Math.abs(bitsPerSec);
  const sign = bitsPerSec < 0 ? '-' : '';
  if (abs >= 1e9) {
    return `${sign}${(abs / 1e9).toFixed(2)} Gbit/s`;
  }
  if (abs >= 1e6) {
    return `${sign}${(abs / 1e6).toFixed(1)} Mbit/s`;
  }
  if (abs >= 1e3) {
    return `${sign}${(abs / 1e3).toFixed(1)} Kbit/s`;
  }
  return `${sign}${abs.toFixed(0)} bit/s`;
}

/**
 * computeBound 计算上下对称的坐标范围。
 *
 * **必须按「同一时刻所有 slave 堆积后的总和」取最大值**：
 * 图是堆积图，Y 轴上任意一条带的高度 = 该 slave 值 + 其下方所有带之和。
 * 若按单条带的最大值定界，堆积总高会超出 Y 轴范围，图形被裁掉顶部/底部
 * （实测多 slave 时 Y 轴明显偏小，就是这个原因）。
 *
 * 对称是为了让 0 轴落在绘图区正中：这样「上传占多高」与「下载占多深」
 * 在视觉上是等价的，两个方向可以直接比较。
 */
export function computeBound(slices: BandwidthSlice[]): number {
  // 注意：这里必须遍历**横坐标范围内的所有时间点**（长度取各序列的最大值），
  // 而不是只遍历 `slices.length` 个点。旧实现外层循环写成了 slices.length，
  // 单 slave 时只检查第 0 个点：若窗口起点恰好是 0（流量刚起来），
  // Y 轴就被钉在 ±1 bit/s，后面 100+ Mbit/s 的数据全被画到轴外。
  const points = slices.reduce((n, s) => Math.max(n, s.up.length, s.down.length), 0);
  let maxAbs = 0;
  for (let i = 0; i < points; i++) {
    // 同一时刻的上传总和与下载总和。
    let sumUp = 0;
    let sumDown = 0;
    for (const slice of slices) {
      sumUp += slice.up[i] ?? 0;
      sumDown += slice.down[i] ?? 0;
    }
    maxAbs = Math.max(maxAbs, Math.abs(sumUp), Math.abs(sumDown));
  }
  return maxAbs > 0 ? maxAbs * 1.08 : 1;
}

/**
 * buildBandwidthOption 构造带宽双向堆积图的 ECharts 配置。
 */
export function buildBandwidthOption(data: BandwidthChartData, theme: ChartTheme): EChartsOption {
  const { ts, slices } = data;
  const bound = computeBound(slices);
  const series: Record<string, unknown>[] = [];

  slices.forEach((slice, idx) => {
    // 上传组：正值，堆叠后位于 0 轴上方。
    series.push({
      id: `up-${slice.id}`,
      name: `↑ ${slice.label ?? slice.id}`,
      unit: 'bit/s',
      type: 'line',
      stack: 'upload',
      // 'samesign'：同符号才累加。配合上传/下载分属两个 stack 组，
      // 两个方向各自独立堆叠，下载组自然落在 0 轴下方。
      stackStrategy: 'samesign',
      data: ts.map((t, i) => [t, slice.up[i] ?? 0]),
      showSymbol: false,
      symbol: 'none',
      lineStyle: { width: 1, color: bandColor(theme.upBands, idx) },
      areaStyle: { color: bandColor(theme.upBands, idx), opacity: 0.5 },
      emphasis: { focus: 'series' },
      // 同一方向内越靠后的 slave 画在上层，保证相邻带的边界清晰。
      z: slices.length - idx,
    });

    // 下载组：负值，堆叠后位于 0 轴下方。
    series.push({
      id: `down-${slice.id}`,
      name: `↓ ${slice.label ?? slice.id}`,
      unit: 'bit/s',
      type: 'line',
      stack: 'download',
      stackStrategy: 'samesign',
      data: ts.map((t, i) => [t, -(slice.down[i] ?? 0)]),
      showSymbol: false,
      symbol: 'none',
      lineStyle: { width: 1, color: bandColor(theme.downBands, idx) },
      areaStyle: { color: bandColor(theme.downBands, idx), opacity: 0.5 },
      emphasis: { focus: 'series' },
      z: idx + 1,
    });
  });

  return {
    backgroundColor: 'transparent',
    animation: true,
    // 实时数据每秒推进一次，用较短的动画时长保持「跟手」感，
    // 同时避免长动画造成的视觉滞后（看起来像卡顿而不是在动）。
    animationDuration: 220,
    animationDurationUpdate: 220,
    animationEasingUpdate: 'linear',
    // 右侧留出图例空间（grid 的 right 是最小留白，containLabel 会再补标签宽度）。
    grid: baseGrid({ top: 16, bottom: 26, right: 118 }),
    legend: {
      type: 'scroll',
      // 图例放右侧：纵向排列，不占用绘图区上方的横向空间。
      // 节点多时可滚动。
      orient: 'vertical',
      right: 0,
      top: 'middle',
      itemWidth: 10,
      itemHeight: 10,
      itemGap: 8,
      textStyle: { color: theme.text, fontSize: 12 },
      inactiveColor: theme.muted,
      // 图例可点击切换：隐藏/显示某条带。
      selectedMode: true,
    },
    tooltip: {
      ...baseTooltip(theme),
      trigger: 'axis',
      axisPointer: {
        type: 'line',
        lineStyle: { color: theme.axisLine, width: 1, type: 'dashed' },
        label: { show: false },
      },
      formatter: (params: unknown) => {
        const list = params as { seriesName: string; value: [number, number]; color: string }[];
        if (!Array.isArray(list) || list.length === 0) {
          return '';
        }
        const head = `<div style="margin-bottom:6px;color:${theme.muted};font-size:11px">${new Date(
          list[0].value[0],
        ).toLocaleTimeString('zh-CN', { hour12: false })}</div>`;
        const rows = list
          .map((p) => {
            const v = Array.isArray(p.value) ? Number(p.value[1]) : 0;
            return `<div style="display:flex;align-items:center;gap:6px;line-height:1.7">
              <span style="width:8px;height:8px;border-radius:2px;background:${p.color};flex:none"></span>
              <span style="color:${theme.text}">${p.seriesName}</span>
              <span style="margin-left:auto;font-family:var(--font-mono);color:${theme.textStrong}">${formatRateLabel(
                v,
              )}</span>
            </div>`;
          })
          .join('');
        return head + rows;
      },
    },
    xAxis: {
      type: 'time',
      min: data.xMin,
      max: data.xMax,
      axisLine: { lineStyle: { color: theme.axisLine } },
      axisTick: { show: false },
      axisLabel: {
        color: theme.muted,
        fontSize: 12,
        hideOverlap: true,
        formatter: (value: number) =>
          new Date(value).toLocaleTimeString('zh-CN', { hour12: false, minute: '2-digit', second: '2-digit' }),
      },
      splitLine: { show: false },
    },
    yAxis: {
      type: 'value',
      // 固定上下界 → 0 轴恒居中（这是本图的核心语义）。
      min: -bound,
      max: bound,
      axisLine: { show: false },
      axisTick: { show: false },
      axisLabel: {
        color: theme.muted,
        fontSize: 12,
        formatter: (value: number) => formatRateLabel(value),
      },
      splitLine: {
        lineStyle: { color: theme.splitLine, width: 1 },
      },
    },
    series,
  } as EChartsOption;
}
