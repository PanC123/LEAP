#!/usr/bin/env node
/**
 * 前端独立验收（A~D 组核心自动化部分）
 *
 * 用 headless Chrome + CDP，避开 --screenshot 的挂起问题：
 *   1. 启动 Chrome --remote-debugging-port
 *   2. 用 CDP 打开每个页面，收集 console.error 与未捕获异常
 *   3. 校验静态资源与 API 可达性
 *   4. 校验「uPlot 已完全移除」
 *
 * 用法：
 *   node scripts/verify-frontend.mjs [baseURL] [password]
 *
 * 默认 baseURL=http://127.0.0.1:19103，password 从环境变量 BENCH_PASSWORD 读
 */

import { spawn } from 'node:child_process';
import { mkdtempSync, existsSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { readFile } from 'node:fs/promises';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '..');
const BASE = process.argv[2] || 'http://127.0.0.1:19103';
const PASSWORD = process.argv[3] || process.env.BENCH_PASSWORD || '';

const CHROME = [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome',
].find((p) => existsSync(p));
if (!CHROME) {
  console.error('找不到 Chrome');
  process.exit(2);
}

const PAGES = [
  ['/login', '登录'],
  ['/overview', '总览'],
  ['/concurrency', '并发测试'],
  ['/baseline', '基线测试'],
  ['/probe', '拨测'],
  ['/reports', '历史报告'],
  ['/slaves', '节点管理'],
  ['/resources', '资源'],
  ['/settings', '设置'],
];

let pass = 0;
let fail = 0;
const ok = (m) => { console.log(`  ✓ ${m}`); pass++; };
const bad = (m) => { console.log(`  ✗ ${m}`); fail++; };

// ── A6: uPlot 必须完全移除 ──────────────────────────────
console.log('--- A6 uPlot 移除检查 ---');
{
  const files = ['web/package.json'];
  const srcDir = join(ROOT, 'web/src');
  const { readdirSync, statSync } = await import('node:fs');
  const walk = (d) => {
    for (const e of readdirSync(d)) {
      const p = join(d, e);
      if (statSync(p).isDirectory()) walk(p);
      else files.push(p.replace(ROOT + '/', ''));
    }
  };
  if (existsSync(srcDir)) walk(srcDir);

  let hits = [];
  for (const f of files) {
    const text = await readFile(join(ROOT, f), 'utf8').catch(() => '');
    text.split('\n').forEach((line, i) => {
      if (/uplot/i.test(line)) hits.push(`${f}:${i + 1}`);
    });
  }
  if (hits.length === 0) ok('uPlot 在 web/src 与 package.json 中 0 处残留');
  else bad(`uPlot 仍有残留 ${hits.length} 处：\n      ${hits.slice(0, 8).join('\n      ')}`);
}

// ── A7: echarts 依赖存在 ────────────────────────────────
console.log('--- A7 ECharts 依赖 ---');
{
  const pkg = JSON.parse(await readFile(join(ROOT, 'web/package.json'), 'utf8'));
  if (pkg.dependencies?.echarts) ok(`echarts 依赖已声明: ${pkg.dependencies.echarts}`);
  else bad('package.json 未声明 echarts');
  if (pkg.dependencies?.uplot) bad('package.json 仍声明 uplot 依赖');
}

// ── 启动 Chrome + CDP ───────────────────────────────────
const PORT = 19333;
const profile = mkdtempSync(join(tmpdir(), 'fe-verify-'));
const chrome = spawn(CHROME, [
  '--headless=new', '--disable-gpu', '--no-sandbox',
  `--remote-debugging-port=${PORT}`,
  `--user-data-dir=${profile}`,
  '--window-size=1600,1000',
  'about:blank',
], { stdio: ['ignore', 'ignore', 'pipe'] });

process.on('exit', () => { try { chrome.kill(); rmSync(profile, { recursive: true, force: true }); } catch {} });

async function cdpTargets() {
  const r = await fetch(`http://127.0.0.1:${PORT}/json/list`);
  return r.json();
}

async function waitForChrome() {
  for (let i = 0; i < 60; i++) {
    try { await cdpTargets(); return true; } catch { await new Promise(r => setTimeout(r, 250)); }
  }
  return false;
}

if (!(await waitForChrome())) {
  console.error('Chrome 调试端口未就绪');
  process.exit(1);
}

console.log('--- B0 登录建立会话 ---');
if (PASSWORD) {
  const targets = await cdpTargets();
  const page = targets.find((t) => t.type === 'page');
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((res) => {
    ws.onopen = () => {
      ws.send(JSON.stringify({ id: 1, method: 'Page.enable' }));
      ws.send(JSON.stringify({ id: 2, method: 'Runtime.enable' }));
      ws.send(JSON.stringify({ id: 3, method: 'Page.navigate',
        params: { url: BASE + '/__verify_login' } }));
    };
    ws.onmessage = (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.method === 'Page.loadEventFired') { ws.close(); res(); }
    };
    ws.onerror = () => { ws.close(); res(); };
    setTimeout(() => { try { ws.close(); } catch {} res(); }, 8000);
  });
  // 在页面上下文里执行登录（同源，Cookie 自动带上）
  const t2 = await cdpTargets();
  const p2 = t2.find((t) => t.type === 'page');
  const ws2 = new WebSocket(p2.webSocketDebuggerUrl);
  await new Promise((res) => {
    ws2.onopen = () => {
      ws2.send(JSON.stringify({ id: 1, method: 'Runtime.evaluate', params: {
        expression: `(()=>{let d=document.createElement("div");d.id="__login_probe";document.body.appendChild(d);fetch("/api/v1/auth/login",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({password:${JSON.stringify(PASSWORD)}})})\n .then(r=>{d.textContent="LOGIN_"+r.status}).catch(e=>{d.textContent="ERR_"+e.message});return 1})()`,
        returnByValue: true,
      }}));
      setTimeout(() => { try { ws2.close(); } catch {} res(); }, 1500);
    };
    ws2.onerror = () => { try { ws2.close(); } catch {} res(); };
  });
  // 读回页面标题（登录脚本会写入 LOGIN_<status>）
  const t3 = await cdpTargets();
  const p3 = t3.find((t) => t.type === 'page');
  const ws3 = new WebSocket(p3.webSocketDebuggerUrl);
  const title = await new Promise((res) => {
    ws3.onopen = () => ws3.send(JSON.stringify({ id: 1, method: 'Runtime.evaluate',
      params: { expression: '(document.getElementById("__login_probe")||{}).textContent||""', returnByValue: true } }));
    ws3.onmessage = (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.id === 1) {
        const v = msg.result?.result?.value;
        res(typeof v === 'string' ? v : '');
        ws3.close();
      }
    };
    ws3.onerror = () => { try { ws3.close(); } catch {} res(''); };
    setTimeout(() => { try { ws3.close(); } catch {} res(''); }, 6000);
  });
  if (/LOGIN_200/.test(title)) ok('登录成功，会话已建立');
  else bad(`登录未成功（页面标题=${title || "(空)"}）`);
} else {
  console.log('  (跳过登录：未提供密码，无法验证受保护页面)');
}

console.log('--- B 组 页面渲染与 JS 错误检查 ---');

// 通过 CDP 新建标签页并收集错误
async function checkPage(path) {
  const targets = await cdpTargets();
  const page = targets.find((t) => t.type === 'page');
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  const errors = [];
  let loaded = false;

  await new Promise((res) => {
    ws.onopen = () => {
      ws.send(JSON.stringify({ id: 1, method: 'Page.enable' }));
      ws.send(JSON.stringify({ id: 2, method: 'Runtime.enable' }));
      ws.send(JSON.stringify({ id: 3, method: 'Page.navigate', params: { url: BASE + path } }));
    };
    ws.onmessage = (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.method === 'Runtime.exceptionThrown') {
        const d = msg.params.exceptionDetails;
        errors.push(`未捕获异常: ${d.exception?.description || d.text}`);
      }
      if (msg.method === 'Runtime.consoleAPICalled' && msg.params.type === 'error') {
        errors.push('console.error: ' + msg.params.args.map((a) => a.value ?? a.description ?? '').join(' '));
      }
      if (msg.method === 'Page.loadEventFired') {
        loaded = true;
        setTimeout(() => { ws.close(); res(); }, 1200);
      }
    };
    ws.onerror = () => { ws.close(); res(); };
    setTimeout(() => { try { ws.close(); } catch {} res(); }, 12000);
  });

  // 取页面标题与根节点内容，判定是否真的渲染了
  const targets2 = await cdpTargets();
  const page2 = targets2.find((t) => t.type === 'page');
  const ws2 = new WebSocket(page2.webSocketDebuggerUrl);
  let info = { title: '', rootHTML: '', textLen: 0 };
  await new Promise((res) => {
    ws2.onopen = () => {
      ws2.send(JSON.stringify({ id: 1, method: 'Runtime.evaluate', params: {
        expression: `JSON.stringify({title: document.title, html: (document.getElementById('root')||document.body).innerHTML.slice(0,4000), textLen: (document.body.innerText||'').length})`,
        returnByValue: true,
      }}));
    };
    ws2.onmessage = (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.id === 1) {
        try { info = JSON.parse(msg.result.result.value); } catch {}
        ws2.close(); res();
      }
    };
    ws2.onerror = () => { ws2.close(); res(); };
    setTimeout(() => { try { ws2.close(); } catch {} res(); }, 8000);
  });

  return { errors, loaded, info };
}

for (const [path, label] of PAGES) {
  const r = await checkPage(path);
  const realErrors = r.errors.filter((e) =>
    !e.includes('favicon') && !e.includes('401') && !e.includes('unauthorized'));
  if (!r.loaded) {
    bad(`${label} (${path}) 页面未加载完成`);
  } else if (realErrors.length) {
    bad(`${label} (${path}) 有 ${realErrors.length} 个 JS 错误：${realErrors[0].slice(0, 120)}`);
  } else if (r.info.textLen < 20) {
    bad(`${label} (${path}) 渲染内容过少（textLen=${r.info.textLen}），疑似白屏`);
  } else {
    ok(`${label} (${path}) 渲染正常，无 JS 错误（文本 ${r.info.textLen} 字符）`);
  }
}

console.log(`\n结果：通过 ${pass} / 失败 ${fail}`);
chrome.kill();
process.exit(fail === 0 ? 0 : 1);
