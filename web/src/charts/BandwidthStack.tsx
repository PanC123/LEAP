/**
 * 带宽双向堆积图（ECharts）。
 *
 * 语义（与设计共识 §4.3 一致）：
 *   - **上传为正、下载为负**，共享同一 Y 轴，0 轴是中心线；
 *   - 多个 slave 时，**同方向内逐个 slave 堆叠**：
 *     up1 在 up2 之下（靠近 0 轴），dn1 在 dn2 之上（靠近 0 轴）；
 *   - 鼠标 tooltip 显示各 slave 的具体数值与单位（bit/s）；
 *   - 图例可点击切换（隐藏/显示某条带）。
 *
 * 与旧版图表实现的差异：
 *   旧版所用的图表库稳定版没有 `stack.groups`，也没有可用的 `fillTo` 语义，
 *   当时只能手写 `series[].paths` 构造链式填充。ECharts 原生支持
 *   `series.stack` + `stackStrategy`，因此这里**直接用原生堆叠**，
 *   不再自己实现路径绘制。
 *
 * 配置构造在 bandwidthOption.ts（纯函数，可被 scripts/verify-bandwidth-chart.mjs 断言）。
 */
import { useMemo } from 'react';

import { Chart } from '../components/Chart';
import { buildBandwidthOption, BandwidthSlice } from './bandwidthOption';
import { ChartTheme } from '../theme/echarts';

export type { BandwidthSlice };

/** BandwidthStackProps 是带宽堆积图属性。 */
export interface BandwidthStackProps {
  /** 时间轴（epoch 毫秒）。 */
  ts: number[];
  /** 各 slave 的带宽序列。 */
  slices: BandwidthSlice[];
  /** 图表高度。 */
  height?: number;
  /** 主题配色。 */
  theme: ChartTheme;
  /** 固定时间轴范围（epoch ms）。 */
  xMin?: number;
  xMax?: number;
}

/**
 * BandwidthStack 渲染正负双向堆积带宽图。
 */
export function BandwidthStack(props: BandwidthStackProps): JSX.Element {
  const { ts, slices, theme } = props;

  const option = useMemo(
    () => buildBandwidthOption({ ts, slices, xMin: props.xMin, xMax: props.xMax }, theme),
    [ts, slices, theme, props.xMin, props.xMax],
  );

  if (ts.length === 0 || slices.length === 0) {
    return (
      <div className="chart" style={{ height: props.height ?? 280 }}>
        <div className="chart__empty">暂无带宽数据</div>
      </div>
    );
  }

  return <Chart option={option} height={props.height ?? 280} />;
}
