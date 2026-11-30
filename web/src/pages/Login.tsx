/**
 * 登录页：管理密码登录。
 */
import { FormEvent, useState } from 'react';

import { api, ApiError } from '../api/client';
import { LanguageToggle } from '../components/LanguageToggle';

/** Login 是管理密码登录页。 */
export default function Login(): JSX.Element {
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  const submit = async (ev: FormEvent) => {
    ev.preventDefault();
    setBusy(true);
    setError('');
    try {
      await api.login(password);
      // 登录成功后整页跳回控制台（会话 Cookie 已下发）。
      location.href = '/';
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '登录失败');
      setBusy(false);
    }
  };

  return (
    <div className="login">
      <div className="login__lang">
        <LanguageToggle />
      </div>
      {/* 品牌图放大 + 虚化后作为背景氛围；用 <img> 而不是 CSS background，
          避免 esbuild 把 url('/logo.png') 当成需要打包的本地资源。 */}
      <img className="login__bg" src="/logo.png" alt="" aria-hidden="true" />
      <form className="login__card" onSubmit={submit}>
        <div className="login__brand">
          <img className="login__logo" src="/logo-mark.png" alt="LEAP" />
          <div>
            <div className="login__title">LEAP</div>
            <div className="login__sub">Artifactory Benchmark · 分布式压测控制台</div>
          </div>
        </div>

        <div className="field">
          <label className="field__label" htmlFor="password">
            管理密码
          </label>
          <input
            id="password"
            type="password"
            value={password}
            autoFocus
            autoComplete="current-password"
            onChange={(e) => setPassword(e.target.value)}
            placeholder="请输入管理密码"
          />
        </div>

        {error ? <p className="error-text">{error}</p> : null}

        <button className="btn btn--block" type="submit" disabled={busy || password.length === 0}>
          {busy ? '登录中…' : '登录'}
        </button>

      </form>
    </div>
  );
}
