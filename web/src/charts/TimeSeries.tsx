/**
 * 通用时序折线图（ECharts）。
 *
 * 语义：表达任意指标随时间的变化（并发数、延迟分位、吞吐、失败率……）。
 *
 * 能力：
 *   - 多序列对比（每条序列独立配色与线型）；
 *   - Y 轴可切换线性/对数（延迟这类量级跨度大的场景很有用）；
 *   - tooltip 显示当前时刻各序列的值 + 单位；
 *   - **平滑更新**：数据点追加时不整图重绘 —— 靠「序列 id 稳定 +
 *     notMerge:false 合并更新 + 关掉补间动画」实现，避免每秒闪烁。
 */
import { useMemo } from 'react';

import { Chart, EChartsOption } from '../components/Chart';
import { useTranslate } from '../i18n';
import { baseGrid, baseTooltip, seriesColor, ChartTheme } from '../theme/echarts';

/** TimeSeriesPoint 是一个采样点。 */
export interface TimeSeriesPoint {
  /** 时间（epoch 毫秒）。 */
  ts: number;
  /** 数值。 */
  value: number;
}

/** TimeSeriesSeries 是一条曲线。 */
export interface TimeSeriesSeries {
  /** 稳定标识（用于 ECharts 匹配序列，保证更新时不重建）。 */
  id: string;
  /** 显示名。 */
  label: string;
  /** 采样点。 */
  points: TimeSeriesPoint[];
  /** 是否虚线（用于「参考值」类序列，如目标并发）。 */
  dashed?: boolean;
  /** 是否填充面积。 */
  area?: boolean;
  /** 指定颜色（CSS 变量或色值）；不传则按序取主题分类色板。 */
  color?: string;
  /**
   * 使用哪一侧纵轴。默认 left；right 用于和主指标量纲不同的辅助指标
   * （例如 TPS 图里的失败率百分比）。
   */
  axis?: 'left' | 'right';
  /** 该序列自己的单位；不传则沿用图表级 unit。 */
  unit?: string;
}

/** TimeSeriesProps 是时序图属性。 */
export interface TimeSeriesProps {
  /** 曲线列表。 */
  series: TimeSeriesSeries[];
  /** 左纵轴单位（显示在轴名与 tooltip 上）。 */
  unit?: string;
  /** 右纵轴单位；仅当存在 axis='right' 的序列时生效。 */
  rightUnit?: string;
  /** 右纵轴固定最大值；不传则使用自动缩放。 */
  rightMax?: number;
  /** 纵轴是否为对数刻度。 */
  logScale?: boolean;
  /** 图表高度。 */
  height?: number;
  /** 主题配色。 */
  theme: ChartTheme;
  /** 是否显示图例。 */
  legend?: boolean;
  /** 固定 X 轴起点（epoch ms）；用于历史任务严格对齐开始/结束时间。 */
  xMin?: number;
  /** 固定 X 轴终点（epoch ms）。 */
  xMax?: number;
}

/** formatValue 按量级格式化数值。 */
function formatValue(value: number, unit?: string): string {
  if (!Number.isFinite(value)) {
    return '—';
  }
  const abs = Math.abs(value);
  let text: string;
  if (abs >= 1e9) {
    text = `${(value / 1e9).toFixed(2)}G`;
  } else if (abs >= 1e6) {
    text = `${(value / 1e6).toFixed(2)}M`;
  } else if (abs >= 1e3) {
    text = `${(value / 1e3).toFixed(1)}K`;
  } else if (abs >= 100) {
    text = value.toFixed(0);
  } else if (abs >= 1) {
    text = value.toFixed(2);
  } else {
    text = value.toFixed(3);
  }
  if (unit === '%') {
    return `${text}%`;
  }
  return unit ? `${text} ${unit}` : text;
}

/**
 * TimeSeries 渲染通用时序图。
 */
export function TimeSeries(props: TimeSeriesProps): JSX.Element {
  const { series, theme } = props;
  const tr = useTranslate();

  const option = useMemo<EChartsOption>(() => {
    const hasRightAxis = series.some((s) => s.axis === 'right');
    const chartSeries = series.map((s, idx) => {
      const color = s.color ?? seriesColor(theme, idx);
      return {
        id: s.id,
        name: tr(s.label),
        type: 'line',
        data: s.points.map((p) => [p.ts, p.value]),
        yAxisIndex: s.axis === 'right' ? 1 : 0,
        showSymbol: false,
        symbol: 'none',
        // 实时推送场景下逐点补间动画会造成「整图在动」的错觉，
        // 关掉补间、只保留数据更新，交由 setOption 的合并更新完成重绘。
        animation: false,
        sampling: 'lttb',
        lineStyle: {
          width: s.dashed ? 1.5 : 2,
          color,
          type: s.dashed ? ('dashed' as const) : ('solid' as const),
          opacity: s.dashed ? 0.85 : 1,
        },
        areaStyle: s.area ? { color, opacity: 0.14 } : undefined,
        emphasis: { focus: 'series' },
        connectNulls: false,
      };
    });

    const leftAxis = {
      type: props.logScale ? 'log' : 'value',
      // 对数轴不能包含 0/负数，兜底给一个正数下界。
      min: props.logScale ? (v: { min: number }) => Math.max(v.min, 0.001) : undefined,
      // 线性轴按**窗口内全部数据**自动缩放，并留 8% 顶部余量：
      // 否则峰值正好贴在绘图区上边缘，既难看清也容易被误以为被裁掉。
      max: props.logScale
        ? undefined
        : (v: { max: number; min: number }) =>
            v.max === v.min ? v.max + 1 : v.max + (v.max - v.min) * 0.08,
      axisLine: { show: false },
      axisTick: { show: false },
      axisLabel: {
        color: theme.muted,
        fontSize: 11,
        formatter: (value: number) => formatValue(value),
      },
      splitLine: { lineStyle: { color: theme.splitLine, width: 1 } },
      name: props.unit,
      nameTextStyle: { color: theme.muted, fontSize: 11, align: 'left' as const },
      nameGap: 12,
    };

    const rightAxis = {
      type: 'value',
      min: 0,
      // 失败率通常远低于 100%；固定 0-100 会把 0.x% 压成一条贴底直线。
      // 未显式指定时按右轴数据自适应，并至少保留 1% 上限。
      max:
        props.rightMax ??
        ((v: { max: number; min: number }) => {
          const top = v.max + (v.max - v.min) * 0.08;
          return Math.max(1, top);
        }),
      axisLine: { show: false },
      axisTick: { show: false },
      axisLabel: {
        color: theme.muted,
        fontSize: 11,
        formatter: (value: number) => formatValue(value, props.rightUnit),
      },
      // 右轴只作为辅助刻度，不重复画网格线，避免和左轴网格叠在一起。
      splitLine: { show: false },
      name: props.rightUnit,
      nameTextStyle: { color: theme.muted, fontSize: 11, align: 'right' as const },
      nameGap: 12,
    };

    return {
      backgroundColor: 'transparent',
      animation: false,
      // 右侧要同时容纳图例和可选的右纵轴刻度：有右轴时多留一些空间。
      grid: baseGrid({
        top: 16,
        bottom: 30,
        right: props.legend === false ? (hasRightAxis ? 70 : 16) : hasRightAxis ? 158 : 118,
      }),
      legend:
        props.legend === false
          ? undefined
          : {
              type: 'scroll',
              // 图例统一放右侧：纵向排列，不占用绘图区上方的横向空间。
              orient: 'vertical',
              right: 0,
              top: 'middle',
              itemWidth: 12,
              itemHeight: 3,
              itemGap: 10,
              textStyle: { color: theme.text, fontSize: 11 },
              inactiveColor: theme.muted,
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
          const list = params as {
            seriesName: string;
            seriesIndex: number;
            value: [number, number];
            color: string;
          }[];
          if (!Array.isArray(list) || list.length === 0) {
            return '';
          }
          const head = `<div style="margin-bottom:6px;color:${theme.muted};font-size:11px">${new Date(
            list[0].value[0],
          ).toLocaleTimeString('zh-CN', { hour12: false })}</div>`;
          const rows = list
            .map((p) => {
              const v = Array.isArray(p.value) ? Number(p.value[1]) : 0;
              // 每个序列可以有自己的单位（TPS 图：左边 TPS，右边失败率 %）。
              const unit = series[p.seriesIndex]?.unit ?? props.unit;
              return `<div style="display:flex;align-items:center;gap:6px;line-height:1.7">
                <span style="width:8px;height:8px;border-radius:2px;background:${p.color};flex:none"></span>
                <span style="color:${theme.text}">${p.seriesName}</span>
                <span style="margin-left:auto;font-family:var(--font-mono);color:${theme.textStrong}">${formatValue(
                  v,
                  unit,
                )}</span>
              </div>`;
            })
            .join('');
          return head + rows;
        },
      },
      xAxis: {
        type: 'time',
        min: props.xMin,
        max: props.xMax,
        axisLine: { lineStyle: { color: theme.axisLine } },
        axisTick: { show: false },
        axisLabel: {
          color: theme.muted,
          fontSize: 11,
          hideOverlap: true,
          formatter: (value: number) =>
            new Date(value).toLocaleTimeString('zh-CN', { hour12: false, minute: '2-digit', second: '2-digit' }),
        },
        splitLine: { show: false },
      },
      yAxis: hasRightAxis ? [leftAxis, rightAxis] : leftAxis,
      series: chartSeries,
    } as EChartsOption;
  }, [series, theme, props.unit, props.logScale, props.legend, props.rightUnit, props.rightMax, tr]);

  const empty = series.every((s) => s.points.length === 0);
  if (empty) {
    return (
      <div className="chart" style={{ height: props.height ?? 280 }}>
        <div className="chart__empty">暂无数据</div>
      </div>
    );
  }

  return <Chart option={option} height={props.height ?? 280} />;
}
