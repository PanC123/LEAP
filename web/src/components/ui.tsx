/**
 * 通用 UI 组件集。
 *
 * 页面只负责「取数 + 组装」，所有重复的卡片/指标块/徽章/表格/表单控件都在这里，
 * 保证视觉与交互在各页面之间完全一致。
 */
import { ChangeEvent, ReactNode, useMemo, useState } from 'react';

/* ── 面板 ───────────────────────────────────────────── */

/** PanelProps 是面板属性。 */
export interface PanelProps {
  /** 面板标题。 */
  title?: ReactNode;
  /** 标题右侧的补充说明。 */
  subtitle?: ReactNode;
  /** 标题栏右侧的操作区。 */
  actions?: ReactNode;
  /** 面板底部说明。 */
  footer?: ReactNode;
  /** 内容区是否去掉内边距（表格类内容用）。 */
  flush?: boolean;
  /** 附加类名。 */
  className?: string;
  children?: ReactNode;
}

/** Panel 是带标题栏的内容卡片。 */
export function Panel(props: PanelProps): JSX.Element {
  const head =
    props.title !== undefined || props.actions !== undefined || props.subtitle !== undefined;
  return (
    <section className={`panel${props.className ? ` ${props.className}` : ''}`}>
      {head ? (
        <header className="panel__header">
          <div>
            <div className="panel__title">{props.title}</div>
            {props.subtitle ? <div className="panel__subtitle">{props.subtitle}</div> : null}
          </div>
          {props.actions ? <div className="panel__actions">{props.actions}</div> : null}
        </header>
      ) : null}
      <div className={`panel__body${props.flush ? ' panel__body--flush' : ''}`}>{props.children}</div>
      {props.footer ? <footer className="panel__footer">{props.footer}</footer> : null}
    </section>
  );
}

/* ── 页头 ───────────────────────────────────────────── */

/** PageHeaderProps 是页头属性。 */
export interface PageHeaderProps {
  /** 页面标题。 */
  title: string;
  /** 标题左侧图标。 */
  icon?: ReactNode;
  /** 标题下方的说明文字。 */
  description?: ReactNode;
  /** 右侧操作区。 */
  actions?: ReactNode;
}

/** PageHeader 是页面顶部的标题区。 */
export function PageHeader(props: PageHeaderProps): JSX.Element {
  return (
    <header className="page-header">
      <div className="page-header__text">
        <h1 className="page-header__title">
          {props.icon ? <span className="page-header__icon">{props.icon}</span> : null}
          {props.title}
        </h1>
        {props.description ? <p className="page-header__desc">{props.description}</p> : null}
      </div>
      {props.actions ? <div className="page-header__actions">{props.actions}</div> : null}
    </header>
  );
}

/* ── 指标块 ─────────────────────────────────────────── */

/** MetricTone 是指标块的语义色调。 */
export type MetricTone = 'default' | 'accent' | 'ok' | 'warn' | 'danger' | 'upload' | 'download';

/** MetricCardProps 是指标块属性。 */
export interface MetricCardProps {
  /** 指标名。 */
  label: ReactNode;
  /** 指标值。 */
  value: ReactNode;
  /** 单位（跟在数值后）。 */
  unit?: string;
  /** 语义色调。 */
  tone?: MetricTone;
  /** 补充说明（通常放在数值下方）。 */
  hint?: ReactNode;
  /** 是否使用强调卡片样式。 */
  accent?: boolean;
}

/** MetricCard 是单个关键指标块。 */
export function MetricCard(props: MetricCardProps): JSX.Element {
  const tone = props.tone ?? 'default';
  const valueClass =
    tone === 'default' ? '' : ` metric__value--${tone}`;
  return (
    <div className={`metric${props.accent ? ' metric--accent' : ''}`}>
      <div className="metric__label">{props.label}</div>
      <div className={`metric__value${valueClass}`}>
        {props.value}
        {props.unit ? <span className="metric__unit">{props.unit}</span> : null}
      </div>
      {props.hint ? <div className="metric__hint">{props.hint}</div> : null}
    </div>
  );
}

/* ── 徽章 ───────────────────────────────────────────── */

/** BadgeTone 是徽章的语义色调。 */
export type BadgeTone = 'ok' | 'warn' | 'danger' | 'info' | 'neutral' | 'upload' | 'download';

/** StatusBadgeProps 是状态徽章属性。 */
export interface StatusBadgeProps {
  /** 徽章文本。 */
  children: ReactNode;
  /** 语义色调。 */
  tone?: BadgeTone;
  /** 悬停提示（解释该徽章的含义）。 */
  title?: string;
}

/** StatusBadge 是状态徽章。 */
export function StatusBadge(props: StatusBadgeProps): JSX.Element {
  return (
    <span className={`badge badge--${props.tone ?? 'neutral'}`} title={props.title}>
      {props.children}
    </span>
  );
}

/** taskStatusTone 把任务状态映射为徽章色调。 */
export function taskStatusTone(status: string): BadgeTone {
  switch (status) {
    case 'running':
      return 'info';
    case 'stopping':
      return 'warn';
    case 'stopped':
      return 'ok';
    case 'failed':
      return 'danger';
    default:
      return 'neutral';
  }
}

/** slaveStateTone 把 slave 状态映射为徽章色调。 */
export function slaveStateTone(state: string): BadgeTone {
  switch (state) {
    case 'trusted':
      return 'ok';
    case 'revoked':
      return 'danger';
    default:
      return 'warn';
  }
}

/* ── 角色 ───────────────────────────────────────────── */

/**
 * isMonitor 判断一个 slave 是否为「监控节点」。
 *
 * monitor 节点只采集 OS 指标，不参与压测：没有并发数、吞吐量、延迟。
 * UI 必须把它与 worker 区分开，否则用户会误以为它在压测但没跑起来。
 */
export function isMonitor(slave: { role?: string }): boolean {
  return slave.role === 'monitor';
}

/** RoleBadgeProps 是角色徽章属性。 */
export interface RoleBadgeProps {
  /** slave 角色。 */
  role?: string;
}

/** RoleBadge 显示 slave 的角色（压测 / 监控）。 */
export function RoleBadge(props: RoleBadgeProps): JSX.Element {
  if (isMonitor(props)) {
    return (
      <StatusBadge tone="info" title="监控节点：只采集 OS 指标，不参与压测">
        监控
      </StatusBadge>
    );
  }
  return (
    <StatusBadge tone="neutral" title="压测节点：执行压测任务">
      压测
    </StatusBadge>
  );
}

/* ── 数据表 ─────────────────────────────────────────── */

/** Column 是数据表的一列定义。 */
export interface Column<T> {
  /** 列键。 */
  key: string;
  /** 表头文本。 */
  title: ReactNode;
  /** 单元格渲染。 */
  render: (row: T, index: number) => ReactNode;
  /** 是否右对齐（数值列）。 */
  numeric?: boolean;
  /** 额外类名。 */
  className?: string;
  /** 列宽。 */
  width?: string;
  /**
   * 排序取值：返回用于比较的值。
   *
   * 不提供则该列不可排序（表头不显示排序箭头）。
   * 字符串按字典序、数字按数值比较、布尔按 false < true。
   */
  sortValue?: (row: T) => string | number | boolean | null | undefined;
}

/** DataTableProps 是数据表属性。 */
export interface DataTableProps<T> {
  /** 列定义。 */
  columns: Column<T>[];
  /** 行数据。 */
  rows: T[];
  /** 行 key。 */
  rowKey: (row: T, index: number) => string;
  /** 空数据提示。 */
  empty?: ReactNode;
  /** 行点击回调（提供后行可点击）。 */
  onRowClick?: (row: T) => void;
  /** 当前选中行的 key。 */
  selectedKey?: string;
  /** 表格最大高度（超出则内部滚动）。 */
  maxHeight?: number;
  /** 初始排序（可选）；不传则按后端返回顺序。 */
  defaultSort?: { key: string; dir: 'asc' | 'desc' };
}

/** DataTable 是通用的数据表格。 */
export function DataTable<T>(props: DataTableProps<T>): JSX.Element {
  const { columns, rows } = props;
  const [sort, setSort] = useState<{ key: string; dir: 'asc' | 'desc' } | null>(
    props.defaultSort ?? null,
  );

  // 排序后的行。sortValue 缺失的行排到末尾（无论升降序）。
  const sorted = useMemo(() => {
    if (!sort) {
      return rows;
    }
    const col = columns.find((c) => c.key === sort.key);
    if (!col?.sortValue) {
      return rows;
    }
    const dir = sort.dir === 'asc' ? 1 : -1;
    const get = col.sortValue;
    return rows
      .map((row, index) => ({ row, index }))
      .sort((a, b) => {
        const va = get(a.row);
        const vb = get(b.row);
        const aEmpty = va === null || va === undefined || va === '';
        const bEmpty = vb === null || vb === undefined || vb === '';
        // 空值恒排末尾，避免「空值排在最前」随升降序翻转。
        if (aEmpty && bEmpty) {
          return a.index - b.index;
        }
        if (aEmpty) {
          return 1;
        }
        if (bEmpty) {
          return -1;
        }
        let cmp = 0;
        if (typeof va === 'number' && typeof vb === 'number') {
          cmp = va - vb;
        } else if (typeof va === 'boolean' && typeof vb === 'boolean') {
          cmp = (va ? 1 : 0) - (vb ? 1 : 0);
        } else {
          cmp = String(va).localeCompare(String(vb), 'zh-CN');
        }
        if (cmp === 0) {
          return a.index - b.index;
        }
        return cmp * dir;
      })
      .map((x) => x.row);
  }, [rows, columns, sort]);

  if (rows.length === 0) {
    return (
      <div className="table__empty">{props.empty ?? '暂无数据'}</div>
    );
  }

  const toggleSort = (key: string) => {
    setSort((prev) => {
      if (!prev || prev.key !== key) {
        return { key, dir: 'asc' };
      }
      // 升 → 降 → 取消排序（回到原始顺序）。
      if (prev.dir === 'asc') {
        return { key, dir: 'desc' };
      }
      return null;
    });
  };

  return (
    <div className="table-wrap" style={props.maxHeight ? { maxHeight: props.maxHeight, overflowY: 'auto' } : undefined}>
      <table className={`table${props.onRowClick ? ' table--clickable' : ''}`}>
        <thead>
          <tr>
            {columns.map((c) => {
              const sortable = !!c.sortValue;
              const active = sort?.key === c.key;
              return (
                <th
                  key={c.key}
                  className={`${c.numeric ? 'num' : ''} ${c.className ?? ''} ${sortable ? 'table__sortable' : ''} ${active ? 'is-sorted' : ''}`}
                  style={c.width ? { width: c.width } : undefined}
                  onClick={sortable ? () => toggleSort(c.key) : undefined}
                  aria-sort={active ? (sort?.dir === 'asc' ? 'ascending' : 'descending') : undefined}
                >
                  <span className="table__sort">
                    {c.title}
                    {sortable ? (
                      <span className="table__sort-icon" aria-hidden="true">
                        {active ? (sort?.dir === 'asc' ? '▲' : '▼') : '⇅'}
                      </span>
                    ) : null}
                  </span>
                </th>
              );
            })}
          </tr>
        </thead>
        <tbody>
          {sorted.map((row, index) => {
            const key = props.rowKey(row, index);
            return (
              <tr
                key={key}
                className={props.selectedKey === key ? 'is-selected' : undefined}
                onClick={props.onRowClick ? () => props.onRowClick?.(row) : undefined}
              >
                {columns.map((c) => (
                  <td key={c.key} className={`${c.numeric ? 'num' : ''} ${c.className ?? ''}`}>
                    {c.render(row, index)}
                  </td>
                ))}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

/* ── 表单控件 ───────────────────────────────────────── */

/** FieldProps 是表单项属性。 */
export interface FieldProps {
  /** 标签。 */
  label: ReactNode;
  /** 控件。 */
  children: ReactNode;
  /** 控件下方的说明。 */
  hint?: ReactNode;
  /** 标签与控件是否同行。 */
  inline?: boolean;
}

/** Field 是一个带标签的表单项。 */
export function Field(props: FieldProps): JSX.Element {
  return (
    <div className={`field${props.inline ? ' field--inline' : ''}`}>
      <label className="field__label">{props.label}</label>
      <div style={{ flex: 1, minWidth: 0 }}>{props.children}</div>
      {props.hint ? <div className="field__hint">{props.hint}</div> : null}
    </div>
  );
}

/** NumberInputProps 是数字输入框属性。 */
export interface NumberInputProps {
  value: number;
  onChange: (value: number) => void;
  min?: number;
  max?: number;
  step?: number;
  disabled?: boolean;
  placeholder?: string;
}

/** NumberInput 是数字输入框（值变化时给出 number）。 */
export function NumberInput(props: NumberInputProps): JSX.Element {
  const handle = (e: ChangeEvent<HTMLInputElement>) => {
    const raw = e.target.value;
    if (raw === '') {
      props.onChange(Number.NaN);
      return;
    }
    props.onChange(Number(raw));
  };
  return (
    <input
      type="number"
      value={Number.isFinite(props.value) ? props.value : ''}
      onChange={handle}
      min={props.min}
      max={props.max}
      step={props.step}
      disabled={props.disabled}
      placeholder={props.placeholder}
    />
  );
}

/* ── 分段控件 ───────────────────────────────────────── */

/** SegmentedOption 是分段控件的一个选项。 */
export interface SegmentedOption<T extends string> {
  value: T;
  label: string;
}

/** SegmentedProps 是分段控件属性。 */
export interface SegmentedProps<T extends string> {
  options: SegmentedOption<T>[];
  value: T;
  onChange: (value: T) => void;
}

/** Segmented 是互斥选项的分段控件。 */
export function Segmented<T extends string>(props: SegmentedProps<T>): JSX.Element {
  return (
    <div className="segmented" role="tablist">
      {props.options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="tab"
          aria-selected={props.value === o.value}
          className={`segmented__item${props.value === o.value ? ' is-active' : ''}`}
          onClick={() => props.onChange(o.value)}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

/* ── 提示条 ─────────────────────────────────────────── */

/** NoticeProps 是提示条属性。 */
export interface NoticeProps {
  tone?: 'ok' | 'warn' | 'danger' | 'info';
  children: ReactNode;
}

/** Notice 是行内提示条。 */
export function Notice(props: NoticeProps): JSX.Element {
  return (
    <div className={`notice${props.tone ? ` notice--${props.tone}` : ''}`}>
      <div className="notice__body">{props.children}</div>
    </div>
  );
}

/* ── 空状态 ─────────────────────────────────────────── */

/** EmptyStateProps 是空状态属性。 */
export interface EmptyStateProps {
  title: string;
  description?: ReactNode;
}

/** EmptyState 是无数据时的占位。 */
export function EmptyState(props: EmptyStateProps): JSX.Element {
  return (
    <div className="empty">
      <div className="empty__title">{props.title}</div>
      {props.description ? <div className="empty__desc">{props.description}</div> : null}
    </div>
  );
}

/* ── 描述列表 ───────────────────────────────────────── */

/** DescListProps 是描述列表属性。 */
export interface DescListProps {
  items: { label: ReactNode; value: ReactNode }[];
}

/** DescList 是键值对展示区（报告详情用）。 */
export function DescList(props: DescListProps): JSX.Element {
  return (
    <div className="dl">
      {props.items.map((item, i) => (
        <div className="dl__item" key={i}>
          <span className="dl__label">{item.label}</span>
          <span className="dl__value">{item.value}</span>
        </div>
      ))}
    </div>
  );
}
