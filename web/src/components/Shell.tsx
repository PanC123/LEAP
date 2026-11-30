/**
 * 应用外壳：左侧固定侧边栏 + 顶部工具条 + 右侧主内容区。
 *
 * 侧边栏承载三块信息：
 *   1. 导航；
 *   2. **master 状态**（SSE 连接是否正常、slave 在线数）；
 *   3. **当前任务状态**（正在跑的任务与并发）。
 * 这三块放在常驻位置，运维人员不必切页就能确认「系统是否健康、现在在压什么」。
 */
import { ReactNode, useEffect, useState } from 'react';

import { api } from '../api/client';
import { useLiveMeta } from '../state/live';
import { ToolIcon, ToolName } from './ToolIcon';
import { LanguageToggle } from './LanguageToggle';

/** NavItem 是一个导航项。 */
export interface NavItem {
  /** 路由路径。 */
  path: string;
  /** 显示名。 */
  label: string;
  /** 通用图标（内联 SVG path）。 */
  icon?: string;
  /** 制品工具品牌图标。 */
  tool?: ToolName;
  /** 导航分组。 */
  group: string;
  /** 别名路径（与 path 等价的深链接，用于高亮匹配）。 */
  aliases?: string[];
}

/** NAV_ITEMS 是全部导航项（按 group 分组渲染）。 */
export const NAV_ITEMS: NavItem[] = [
  {
    path: '/',
    label: '总览',
    icon: 'M3 12l9-8 9 8M5 10v10h5v-6h4v6h5V10',
    group: '监控',
    aliases: ['/overview'],
  },
  {
    path: '/concurrency',
    label: '并发压测',
    icon: 'M4 18V9m5 9V5m5 13v-7m5 7V8',
    group: '压测',
    aliases: ['/concurrent'],
  },
  { path: '/baseline', label: '基线测试', icon: 'M4 19h16M7 16V9m5 7V5m5 11v-4', group: '压测' },
  { path: '/probe', label: 'HTTP 拨测', icon: 'M10 14a4 4 0 005.6 0l3-3a4 4 0 00-5.6-5.6l-1.2 1.2M14 10a4 4 0 00-5.6 0l-3 3a4 4 0 005.6 5.6l1.2-1.2', group: '压测' },
  { path: '/maven', label: 'Maven 压测', tool: 'maven', group: '压测' },
  { path: '/artifacts/npm', label: 'Npm 压测', tool: 'npm', group: '压测' },
  { path: '/artifacts/pip', label: 'Python 压测', tool: 'pip', group: '压测' },
  { path: '/artifacts/docker', label: 'Docker 压测', tool: 'docker', group: '压测' },
  { path: '/reports', label: '历史报告', icon: 'M6 3h9l4 4v14H6zM14 3v5h5M9 13h7M9 17h7', group: '分析' },
  { path: '/slaves', label: 'Slave 管理', icon: 'M4 5h16v5H4zM4 14h16v5H4zM7 7.5h.01M7 16.5h.01', group: '集群' },
  { path: '/resources', label: '凭据与目标', icon: 'M15 7a3 3 0 11-6 0 3 3 0 016 0zM4 21v-1a5 5 0 0110 0v1M17 11h5v9h-5z', group: '集群' },
  { path: '/scripts', label: '脚本下发', icon: 'M4 4h16v16H4zM7 8l3 2-3 2M12 14h5', group: '系统' },
  { path: '/tools', label: '工具配置', icon: 'M14 6a4 4 0 01-5.6 3.6L5 13l3 3 3.4-3.4A4 4 0 0114 6zM14 6l4 4M5 19l2-2', group: '系统' },
  { path: '/settings', label: '设置', icon: 'M12 15a3 3 0 100-6 3 3 0 000 6zM19.4 15a1.6 1.6 0 00.3 1.8l.1.1a2 2 0 11-2.8 2.8l-.1-.1a1.6 1.6 0 00-1.8-.3 1.6 1.6 0 00-1 1.5V21a2 2 0 11-4 0v-.1A1.6 1.6 0 009 19.4a1.6 1.6 0 00-1.8.3l-.1.1a2 2 0 11-2.8-2.8l.1-.1a1.6 1.6 0 00.3-1.8 1.6 1.6 0 00-1.5-1H3a2 2 0 110-4h.1A1.6 1.6 0 004.6 9a1.6 1.6 0 00-.3-1.8l-.1-.1a2 2 0 112.8-2.8l.1.1a1.6 1.6 0 001.8.3H9a1.6 1.6 0 001-1.5V3a2 2 0 114 0v.1a1.6 1.6 0 001 1.5 1.6 1.6 0 001.8-.3l.1-.1a2 2 0 112.8 2.8l-.1.1a1.6 1.6 0 00-.3 1.8V9a1.6 1.6 0 001.5 1H21a2 2 0 110 4h-.1a1.6 1.6 0 00-1.5 1z', group: '系统' },
];

/**
 * matchNavItem 找出当前路径对应的导航项。
 *
 * 别名（/overview、/concurrent）与主路径（/、/concurrency）等价，
 * 因此高亮判断要同时看两者。
 */
export function matchNavItem(path: string): NavItem | undefined {
  return NAV_ITEMS.find(
    (i) =>
      path === i.path ||
      (i.aliases ?? []).includes(path) ||
      path.startsWith(`${i.path}/`),
  );
}

/** taskRoute 把任务类型映射到对应页面（侧边栏「当前任务」点击跳转）。 */
export function taskRoute(kind: string, id: string): string {
  switch (kind) {
    case 'http_probe':
      return '/probe';
    case 'baseline':
      return '/baseline';
    case 'maven':
      return '/maven';
    case 'npm':
      return '/artifacts/npm';
    case 'pip':
      return '/artifacts/pip';
    case 'docker':
      return '/artifacts/docker';
    case 'generic_upload':
    case 'generic_download':
    case 'generic_mixed':
      return '/concurrency';
    default:
      // 类型未知（例如浏览器刚连上、只有快照没有 task 事件）时退到报告详情。
      return `/reports/${id}`;
  }
}

/** ShellProps 是外壳属性。 */
export interface ShellProps {
  /** 当前路由路径。 */
  path: string;
  /** 导航回调。 */
  onNavigate: (path: string) => void;
  /** 顶部工具条内容。 */
  toolbar?: ReactNode;
  /** 注销回调。 */
  onLogout?: () => void;
  /** 主内容区。 */
  children: ReactNode;
}

/** Shell 渲染应用外壳。 */
export function Shell(props: ShellProps): JSX.Element {
  const meta = useLiveMeta();
  const [masterVersion, setMasterVersion] = useState('');
  useEffect(() => {
    api.version().then((v) => setMasterVersion(v.version)).catch(() => undefined);
  }, []);

  const groups = Array.from(new Set(NAV_ITEMS.map((i) => i.group)));
  const trusted = meta.slaves.filter((s) => s.state === 'trusted');
  const workerTotal = trusted.filter((s) => s.role !== 'monitor').length;
  const workerOnline = trusted.filter((s) => s.role !== 'monitor' && s.online).length;
  const monitorTotal = trusted.filter((s) => s.role === 'monitor').length;
  const monitorOnline = trusted.filter((s) => s.role === 'monitor' && s.online).length;
  const current = matchNavItem(props.path);

  const connTone =
    meta.connection === 'open' ? 'ok' : meta.connection === 'connecting' ? 'warn' : 'danger';
  const connLabel =
    meta.connection === 'open' ? '已连接' : meta.connection === 'connecting' ? '连接中' : '已断开';

  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="sidebar__brand" title="LEAP · 分布式压测控制台">
          <img className="sidebar__logo-img" src="/logo-mark.png" alt="LEAP" />
          <div>
            <div className="sidebar__title sidebar__title--product">LEAP</div>
            <div className="sidebar__subtitle">Artifactory Benchmark</div>
          </div>
        </div>

        <div className="sidebar__scroll">
          {groups.map((group) => (
            <div className="sidebar__section" key={group}>
              <div className="sidebar__section-title">{group}</div>
              {NAV_ITEMS.filter((i) => i.group === group).map((item) => {
                const active = matchNavItem(props.path) === item;
                return (
                  <a
                    key={item.path}
                    href={item.path}
                    className={`nav__item${active ? ' nav__item--active' : ''}`}
                    onClick={(e) => {
                      e.preventDefault();
                      props.onNavigate(item.path);
                    }}
                  >
                    {item.tool ? (
                      <ToolIcon name={item.tool} size={17} colored className="nav__icon nav__icon--brand" />
                    ) : (
                      <svg className="nav__icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round">
                        <path d={item.icon} />
                      </svg>
                    )}
                    {item.label}
                  </a>
                );
              })}
            </div>
          ))}
        </div>

        <div className="sidebar__footer">
          <div className="statusline">
            <span className={`dot dot--${connTone}`} />
            <span className="statusline__label">SSE</span>
            <span className="statusline__value">{connLabel}</span>
          </div>
          <div className="statusline">
            <span className="dot dot--ok" />
            <span className="statusline__label">压测在线</span>
            <span className="statusline__value">
              {workerOnline} / {workerTotal}
            </span>
          </div>
          <div className="statusline">
            <span className="dot dot--ok" />
            <span className="statusline__label">监控在线</span>
            <span className="statusline__value">
              {monitorOnline} / {monitorTotal}
            </span>
          </div>
          <div className="statusline">
            <span className="dot dot--ok" />
            <span className="statusline__label">master</span>
            <span className="statusline__value">{masterVersion || '—'}</span>
          </div>
          {meta.activeTask ? (
            <button
              type="button"
              className="statusline statusline--link"
              style={{ marginTop: 'var(--space-3)' }}
              title="打开当前任务所在页面"
              onClick={() =>
                props.onNavigate(taskRoute(meta.activeTask?.kind ?? '', meta.activeTask?.id ?? ''))
              }
            >
              {/* 任务在跑时用呼吸指示点：运维余光即可看出「还在压」。 */}
              <span
                className={`dot ${meta.activeTask.status === 'running' ? 'dot--pulse' : 'dot--warn'}`}
              />
              <span className="statusline__label">当前任务</span>
              <span className="statusline__value">
                {meta.activeTask.status === 'running'
                  ? `运行中 · 并发 ${meta.activeTask.target_concurrency}`
                  : meta.activeTask.status}
              </span>
            </button>
          ) : (
            <div className="statusline" style={{ marginTop: 'var(--space-3)' }}>
              <span className="dot dot--warn" />
              <span className="statusline__label">当前任务</span>
              <span className="statusline__value">空闲</span>
            </div>
          )}
        </div>
      </aside>

      <div className="main">
        <header className="topbar">
          <nav className="breadcrumb">
            {current?.group ?? '控制台'}
            <span className="breadcrumb__sep">/</span>
            <span className="breadcrumb__current">{current?.label ?? props.path}</span>
          </nav>
          <div className="topbar__spacer" />
          <div className="topbar__group">
            {props.toolbar}
            <LanguageToggle />
            {props.onLogout ? (
              <button className="btn btn--secondary btn--sm" onClick={props.onLogout} title="退出当前登录">
                注销
              </button>
            ) : null}
          </div>
        </header>
        <main className="content">
          <div className="content__inner">{props.children}</div>
        </main>
      </div>
    </div>
  );
}
