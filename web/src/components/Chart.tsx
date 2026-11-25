/**
 * ECharts 薄封装。
 *
 * 为什么自己写而不用 echarts-for-react：
 *   - echarts-for-react 的核心价值是「React 生命周期 ↔ ECharts 实例」同步，
 *     而我们需要的行为比它更具体（局部更新、主题热切换、ResizeObserver、流式动画节奏），
 *     用它反而要绕过它的默认 setOption 语义；
 *   - 自己封装可以把「init / resize / dispose / 局部 setOption」收敛到一处，
 *     杜绝重复代码与实例泄漏（每个图表组件一个实例，卸载必销毁）。
 *
 * 按需引入：只注册用到的图表与组件，避免把整个 ECharts 打进产物。
 */
import { useEffect, useRef } from 'react';
import * as echarts from 'echarts/core';
import { HeatmapChart, LineChart } from 'echarts/charts';
import {
  GridComponent,
  LegendComponent,
  MarkLineComponent,
  TooltipComponent,
  VisualMapComponent,
} from 'echarts/components';
import { CanvasRenderer } from 'echarts/renderers';
import type { EChartsOption } from 'echarts';

echarts.use([
  LineChart,
  HeatmapChart,
  GridComponent,
  TooltipComponent,
  LegendComponent,
  VisualMapComponent,
  MarkLineComponent,
  CanvasRenderer,
]);

export { echarts };
export type { EChartsOption };

/** ChartEventMap 是图表事件回调表。 */
export type ChartEventMap = Record<string, (params: unknown) => void>;

/** ChartProps 是图表组件属性。 */
export interface ChartProps {
  /** 完整的 ECharts 配置。 */
  option: EChartsOption;
  /** 图表高度（px）。 */
  height?: number;
  /** 附加类名。 */
  className?: string;
  /** 事件回调表（如 click / legendselectchanged）。 */
  onEvents?: ChartEventMap;
  /**
   * 是否整体替换配置。
   *
   * 默认 false（合并更新）：这是「不整图重绘闪烁」的关键 —— 合并时 ECharts
   * 只更新变化的部分并做增量动画。若传 true 则会丢弃旧配置重建，
   * 仅在数据结构发生根本性变化（如维度切换）时才需要。
   */
  replace?: boolean;
}

/**
 * Chart 渲染一个 ECharts 图表。
 *
 * 生命周期约定：
 *   - 首次挂载：init 实例并 setOption；
 *   - option 变化：合并 setOption（局部更新 + 增量动画）；
 *   - 容器尺寸变化：ResizeObserver 触发 resize（不重建实例）；
 *   - 卸载：dispose 实例并断开 observer（无内存泄漏）。
 */
export function Chart(props: ChartProps): JSX.Element {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<echarts.ECharts | null>(null);
  const eventsRef = useRef<ChartEventMap | undefined>(props.onEvents);
  eventsRef.current = props.onEvents;

  // 事件绑定在实例创建时一次完成，回调始终指向最新的 eventsRef。
  useEffect(() => {
    const host = hostRef.current;
    if (!host) {
      return;
    }
    const chart = echarts.init(host, undefined, { renderer: 'canvas' });
    chartRef.current = chart;

    const handler = (name: string) => (params: unknown) => {
      eventsRef.current?.[name]?.(params);
    };
    const bound: string[] = [];
    for (const name of Object.keys(props.onEvents ?? {})) {
      chart.on(name, handler(name));
      bound.push(name);
    }

    // 容器尺寸变化 → resize。ECharts 自带的 window resize 监听不覆盖
    // 侧边栏折叠 / 分栏这类「容器变了但窗口没变」的场景。
    const observer = new ResizeObserver(() => {
      chart.resize();
    });
    observer.observe(host);

    return () => {
      observer.disconnect();
      for (const name of bound) {
        chart.off(name, handler(name));
      }
      chart.dispose();
      chartRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) {
      return;
    }
    // notMerge: false → 合并更新，ECharts 只重绘变化的部分。
    // lazyUpdate: true → 把连续的 setOption 合并到下一帧执行。
    chart.setOption(props.option, {
      notMerge: props.replace ?? false,
      lazyUpdate: true,
      silent: false,
    });
  }, [props.option, props.replace]);

  return (
    <div
      ref={hostRef}
      className={`chart${props.className ? ` ${props.className}` : ''}`}
      style={{ height: props.height ?? 280 }}
    />
  );
}
