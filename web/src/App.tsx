/**
 * 应用根组件：路由 + 全局 Provider + 登录守卫。
 *
 * 页面组件全部走 React.lazy 动态 import，配合 esbuild 的代码分割：
 * 首屏只加载外壳与总览页所需代码，其余页面按需拉取。
 * 样式统一由 main.tsx 引入的全局 CSS 提供（页面组件不各自 import CSS，
 * 避免 CSS 被打进异步 chunk 后无法被浏览器自动加载）。
 */
import { Suspense, lazy, useEffect, useState } from 'react';
import { BrowserRouter, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom';

import { api, ApiError, setUnauthorizedHandler } from './api/client';
import { Shell } from './components/Shell';
import { LanguageProvider, Localize } from './i18n';
import { LiveProvider } from './state/live';
import { ThemeProvider, useTheme } from './state/theme';

const Login = lazy(() => import('./pages/Login'));
const Overview = lazy(() => import('./pages/Overview'));
const Concurrent = lazy(() => import('./pages/Concurrent'));
const Baseline = lazy(() => import('./pages/Baseline'));
const Probe = lazy(() => import('./pages/Probe'));
const Maven = lazy(() => import('./pages/Maven'));
const Artifact = lazy(() => import('./pages/Artifact'));
const Scripts = lazy(() => import('./pages/Scripts'));
const Reports = lazy(() => import('./pages/Reports'));
const Slaves = lazy(() => import('./pages/Slaves'));
const Resources = lazy(() => import('./pages/Resources'));
const Tools = lazy(() => import('./pages/Tools'));
const Settings = lazy(() => import('./pages/Settings'));

/** PageFallback 是异步页面加载中的占位。 */
function PageFallback(): JSX.Element {
  return (
    <div className="chart__empty" style={{ padding: 'var(--space-8)' }}>
      加载中…
    </div>
  );
}

/** ThemeToggle 是顶栏的主题切换按钮。 */
function ThemeToggle(): JSX.Element {
  const { mode, toggle } = useTheme();
  return (
    <button className="btn btn--secondary btn--sm" onClick={toggle} title="切换深色 / 浅色主题">
      {mode === 'dark' ? '浅色' : '深色'}
    </button>
  );
}

/** Authenticated 是登录后的应用主体。 */
function Authenticated(): JSX.Element {
  const location = useLocation();
  const navigate = useNavigate();
  const [ready, setReady] = useState(false);
  const [authed, setAuthed] = useState(false);

  // 会话失效时做**路由级**跳转（不整页刷新）。
  // 整页跳转会丢掉 SPA 状态并重载整个应用，在操作进行中触发尤其突兀。
  useEffect(() => {
    return setUnauthorizedHandler(() => {
      setAuthed(false);
      if (!location.pathname.startsWith('/login')) {
        navigate('/login', { replace: true });
      }
    });
    // location.pathname 变化时重新注册，让回调始终看到最新路径。
  }, [location.pathname, navigate]);

  useEffect(() => {
    let cancelled = false;
    api
      .session()
      .then(() => {
        if (!cancelled) {
          setAuthed(true);
          setReady(true);
        }
      })
      .catch((e) => {
        if (cancelled) {
          return;
        }
        // 401 属于预期结果（未登录），其他错误也按未登录处理并展示登录页。
        if (!(e instanceof ApiError) || e.status !== 401) {
          // 保留原样：登录页会提示。
        }
        setAuthed(false);
        setReady(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  if (!ready) {
    return <PageFallback />;
  }

  if (!authed) {
    return (
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route path="*" element={<Navigate to="/login" replace state={{ from: location.pathname }} />} />
      </Routes>
    );
  }

  const logout = async () => {
    try {
      await api.logout();
    } catch {
      // 即使服务端会话已失效，也要回到登录页。
    }
    setAuthed(false);
    navigate('/login', { replace: true });
  };

  return (
    <Shell path={location.pathname} onNavigate={(p) => navigate(p)} toolbar={<ThemeToggle />} onLogout={() => void logout()}>
      <Suspense fallback={<PageFallback />}>
        <Routes>
          <Route path="/" element={<Overview />} />
          {/* 别名路由：验收清单与外部书签使用 /overview、/concurrent。 */}
          <Route path="/overview" element={<Overview />} />
          <Route path="/concurrency" element={<Concurrent />} />
          <Route path="/concurrent" element={<Concurrent />} />
          <Route path="/baseline" element={<Baseline />} />
          <Route path="/probe" element={<Probe />} />
          <Route path="/maven" element={<Maven />} />
          <Route path="/artifacts/:tool" element={<Artifact />} />
          <Route path="/scripts" element={<Scripts />} />
          <Route path="/reports" element={<Reports />} />
          <Route path="/reports/:id" element={<Reports />} />
          <Route path="/slaves" element={<Slaves />} />
          <Route path="/resources" element={<Resources />} />
          <Route path="/tools" element={<Tools />} />
          <Route path="/settings" element={<Settings />} />
          <Route path="/login" element={<Navigate to="/" replace />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </Suspense>
    </Shell>
  );
}

/** App 是应用根组件。 */
export function App(): JSX.Element {
  return (
    <ThemeProvider>
      <LanguageProvider>
        <Localize />
        <BrowserRouter>
          <LiveProvider>
            <Authenticated />
          </LiveProvider>
        </BrowserRouter>
      </LanguageProvider>
    </ThemeProvider>
  );
}
