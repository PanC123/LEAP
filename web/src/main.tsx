/**
 * 应用入口。
 *
 * 样式全部在这里统一引入（全局 CSS），页面组件不各自 import CSS：
 * 产物用 ES module + 代码分割，异步 chunk 里的 CSS 浏览器不会自动加载，
 * 因此样式必须全部收在入口的 app.css 里。
 */
import { createRoot } from 'react-dom/client';

import { App } from './App';
import './theme/tokens.css';
import './theme/app.css';

const mount = document.getElementById('root');
if (!mount) {
  throw new Error('找不到 #root 挂载点');
}

createRoot(mount).render(<App />);
