#!/usr/bin/env node
/**
 * 带宽堆积图的前端像素级验收（headless Chrome）
 *
 * 目的：独立验证「数据层手工累加 + 自定义 series[].paths 链式填充」实现正确，
 *       且下载组确实渲染在 0 轴下方。
 *
 * 用法：
 *   node scripts/verify-bandwidth.mjs
 *
 * 原理：
 *   1. 起一个本地静态服务器（提供 uPlot 与测试页）
 *   2. 起一个结果接收服务器
 *   3. 用 headless Chrome 打开测试页，页面执行像素探测后 POST 结果回来
 *   4. 断言四个堆积带各自着色、组外无溢出、方向正确
 *
 * 关键（实测踩坑）：
 *   - uPlot 的 _commit() 是异步微任务，探测前必须让出微任务链
 *   - valToPos(val, scale, true) 返回 canvas 像素（含 dpr），别除以 CSS 尺寸
 *   - 探测点的 x 必须与计算 y 时用同一个数据索引
 */

import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { dirname, join, resolve } from 'node:path';
import { mkdtempSync, existsSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '..');
const UPLOT_DIST = join(ROOT, 'web/node_modules/uplot/dist');

const CHROME = [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome',
  '/usr/bin/chromium',
].find((p) => existsSync(p));

if (!CHROME) {
  console.error('找不到 Chrome/Chromium，无法执行像素级验收');
  process.exit(2);
}
if (!existsSync(UPLOT_DIST)) {
  console.error(`找不到 uPlot：${UPLOT_DIST}，请先在 web/ 下执行 npm install`);
  process.exit(2);
}

const PORT_STATIC = 19110;
const PORT_RESULT = 19111;

const stackedPathsSource = `
function stackedPaths(self, seriesIdx, idx0, idx1) {
  const ys = self.data[seriesIdx];
  const prev = self.series[seriesIdx]._stackPrev;
  const px = (v) => self.valToPos(v, 'y', true);
  const X = (i) => self.valToPos(self.data[0][i], 'x', true);
  const stroke = new Path2D();
  stroke.moveTo(X(idx0), px(ys[idx0]));
  for (let i = idx0 + 1; i <= idx1; i++) stroke.lineTo(X(i), px(ys[i]));
  const fill = new Path2D();
  fill.moveTo(X(idx0), px(ys[idx0]));
  for (let i = idx0 + 1; i <= idx1; i++) fill.lineTo(X(i), px(ys[i]));
  if (prev != null) { const pys = self.data[prev];
    for (let i = idx1; i >= idx0; i--) fill.lineTo(X(i), px(pys[i]));
  } else { for (let i = idx1; i >= idx0; i--) fill.lineTo(X(i), px(0)); }
  fill.closePath();
  return { stroke, fill, clip: null, flags: 0 };
}`;

const cumulateSource = `
function cumulate(arrays){const n=arrays.length?arrays[0].length:0;const acc=new Array(n).fill(0);
  return arrays.map(a=>{const o=new Array(n);for(let i=0;i<n;i++)o[i]=acc[i]+a[i];
    for(let i=0;i<n;i++)acc[i]+=a[i];return o;});}`;

const selfCheckSource = `
function runDirectionSelfCheck(plot) {
  const zeroPos = plot.valToPos(0, 'y', true);
  const upPos = plot.valToPos(Math.abs(plot.scales.y.min ?? 0) + 1, 'y', true);
  const dnPos = plot.valToPos(Math.min(plot.scales.y.min ?? -1, -1), 'y', true);
  const ok = dnPos > zeroPos && upPos < zeroPos;
  return { ok, zeroPos, upPos, dnPos,
    detail: "0轴 y=" + zeroPos.toFixed(1) + "，正值 y=" + upPos.toFixed(1) + "，负值 y=" + dnPos.toFixed(1) };
}`;

const PAGE = `<!DOCTYPE html><html><head><meta charset="utf-8">
<link rel="stylesheet" href="/uPlot.min.css">
<style>body{margin:0;background:#0d1117;color:#c9d1d9;font:12px monospace}
#out{padding:10px;white-space:pre-wrap}#c{width:640px;height:260px}</style>
</head><body><div id="c"></div><pre id="out">RUNNING</pre>
<script src="/uPlot.iife.min.js"></script>
<script>
window.onerror=function(m,src,l,c){var o=document.getElementById("out");o.textContent="WINDOW_ERROR: "+m+" @"+l+":"+c;};
</script>
<script>
${stackedPathsSource}
${cumulateSource}
${selfCheckSource}
const L=[];const out=document.getElementById("out");
function earlyReport(){const x=new XMLHttpRequest();x.open("POST","http://127.0.0.1:${PORT_RESULT}/early",true);x.send("LOADED");}

function log(s){L.push(s);out.textContent=L.join("\\n");}
function report(){
  const xhr=new XMLHttpRequest();
  xhr.open("POST","http://127.0.0.1:${PORT_RESULT}/r",true);
  xhr.send(L.join("\\n"));
}
out.textContent='LOADED_JS';earlyReport();
try{
  const N=40, xs=Array.from({length:N},(_,i)=>i);
  const up1=xs.map(i=>100+i), up2=xs.map(i=>50+i);
  const dn1=xs.map(i=>-(60+i)), dn2=xs.map(i=>-(30+i));
  const U=cumulate([up1,up2]), D=cumulate([dn1,dn2]);
  const series=[
    {label:"time"},
    {label:"up1",stroke:"#f97583",fill:"rgba(249,117,131,.55)",paths:stackedPaths,_stackPrev:null},
    {label:"up2",stroke:"#ffb86c",fill:"rgba(255,184,108,.55)",paths:stackedPaths,_stackPrev:1},
    {label:"dn1",stroke:"#6cb6ff",fill:"rgba(108,182,255,.55)",paths:stackedPaths,_stackPrev:null},
    {label:"dn2",stroke:"#c39cff",fill:"rgba(195,156,255,.55)",paths:stackedPaths,_stackPrev:3}];
  const plot=new uPlot({width:640,height:260,series,axes:[{show:false},{show:true}]},
    [xs,U[0],U[1],D[0],D[1]],document.getElementById("c"));
  // 让出微任务链，等 uPlot 的 _commit 完成
  Promise.resolve().then(()=>Promise.resolve()).then(()=>Promise.resolve()).then(()=>{
    try{
      const chk=runDirectionSelfCheck(plot);
      log("方向自检："+(chk.ok?"通过":"失败")+" —— "+chk.detail);
      const mid=Math.floor(N/2);
      const x=Math.round(plot.valToPos(xs[mid],"x",true));
      const yOf=(v)=>plot.valToPos(v,"y",true);
      const probe=(l,y)=>{const d=plot.ctx.getImageData(x,Math.round(y),1,1).data;
        return "  "+l+" rgba("+d[0]+","+d[1]+","+d[2]+","+d[3]+")";};
      log(probe("up1带(0~up1)  ",(yOf(0)+yOf(U[0][mid]))/2));
      log(probe("up2带(up1~up2)",(yOf(U[0][mid])+yOf(U[1][mid]))/2));
      log(probe("dn1带(0~dn1)  ",(yOf(0)+yOf(D[0][mid]))/2));
      log(probe("dn2带(dn1~dn2)",(yOf(D[0][mid])+yOf(D[1][mid]))/2));
      log(probe("组外顶部      ",yOf(U[1][mid])/2-15));
      log(probe("组外底部      ",yOf(D[1][mid])+15));
    }catch(e){ log("探测异常："+e.message); }
    report();
  });
}catch(e){ log("构造失败："+e.message); report(); }
</script></body></html>`;




function serveStatic() {
  return new Promise((res) => {
    const srv = createServer(async (req, r) => {
      const url = (req.url || '/').split('?')[0];
      console.log('  [static] ' + req.method + ' ' + url);
      const map = {
        '/': [join(UPLOT_DIST, 'uPlot.iife.min.js'), 'text/javascript'],
        '/uPlot.iife.min.js': [join(UPLOT_DIST, 'uPlot.iife.min.js'), 'text/javascript'],
        '/uPlot.min.css': [join(UPLOT_DIST, 'uPlot.min.css'), 'text/css'],
        '/v.html': [null, 'text/html'],
      };
      if (url === '/v.html') {
        r.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
        r.end(PAGE);
        return;
      }
      const hit = map[url];
      if (!hit || !hit[0]) {
        r.writeHead(404);
        r.end('not found');
        return;
      }
      try {
        const buf = await readFile(hit[0]);
        r.writeHead(200, { 'Content-Type': hit[1] });
        r.end(buf);
      } catch {
        r.writeHead(500);
        r.end('read error');
      }
    });
    srv.listen(PORT_STATIC, '127.0.0.1', () => res(srv));
  });
}

function serveResult() {
  // 返回 { srv, wait }：wait 在收到最终结果后 resolve
  let resolveFn;
  const wait = new Promise((res) => { resolveFn = res; });
  const srv = createServer((req, r) => {
    if (req.method !== 'POST') { r.writeHead(405); r.end(); return; }
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      const text = Buffer.concat(chunks).toString('utf8');
      console.log('  [result] POST ' + JSON.stringify(text.slice(0, 60)));
      r.writeHead(200);
      r.end('ok');
      if (text !== 'LOADED') { resolveFn(text); srv.close(); }
    });
  });
  srv.listen(PORT_RESULT, '127.0.0.1');
  return { srv, wait };
}

const parseRGBA = (line) => {
  const m = line.match(/rgba\((\d+),(\d+),(\d+),(\d+)\)/);
  return m ? { r: +m[1], g: +m[2], b: +m[3], a: +m[4] } : null;
};

const classify = (c) => {
  if (!c || c.a < 20) return 'empty';
  if (c.r > 200 && c.g < 160) return 'up1';
  if (c.r > 200 && c.g > 150 && c.b < 150) return 'up2';
  if (c.b > 190 && c.r < 160) return 'dn1';
  if (c.b > 150 && c.r > 110 && c.r < 225 && c.g > 120 && c.g < 205) return 'dn2';
  return 'other';
};

const staticSrv = await serveStatic();
console.log(`静态服务器 :${PORT_STATIC}  已启动`);

const { srv: resultSrv, wait: resultWait } = serveResult();

console.log('启动 headless Chrome…');
const chromeOut = [];
const chrome = spawn(CHROME, [
  '--headless=new',
  '--disable-gpu',
  '--no-sandbox',
  '--virtual-time-budget=10000',
  `--user-data-dir=${mkdtempSync(join(tmpdir(), 'bwv-'))}`,
  `http://127.0.0.1:${PORT_STATIC}/v.html`,
], { stdio: ['ignore', 'pipe', 'pipe'] });
chrome.stdout.on('data', (d) => chromeOut.push(d));
chrome.stderr.on('data', () => {});

const text = await Promise.race([
  resultWait,
  new Promise((res) => setTimeout(() => res(null), 25000)),
]);
chrome.kill();
staticSrv.close();
resultSrv.close();

if (!text) {
  console.error('未能获取验证结果（Chrome 可能未能在虚拟时间内完成渲染）');
  const dom = Buffer.concat(chromeOut).toString('utf8');
  const m = dom.match(/<pre id="out">([\s\S]*?)<\/pre>/);
  if (m) {
    console.error('--- 页面 DOM 输出 ---');
    console.error(m[1]);
  } else {
    console.error('（未取到 DOM）');
  }
  process.exit(1);
}

console.log('--- 页面输出 ---');
console.log(text);

const lines = text.split('\n');
const dirLine = lines.find((l) => l.includes('方向自检'));
const dirOk = dirLine ? dirLine.includes('通过') : false;

const pick = (label) => {
  const l = lines.find((x) => x.includes(label));
  return l ? classify(parseRGBA(l)) : 'missing';
};

const cases = [
  ['up1带(0~up1)  ', 'up1'],
  ['up2带(up1~up2)', 'up2'],
  ['dn1带(0~dn1)  ', 'dn1'],
  ['dn2带(dn1~dn2)', 'dn2'],
  ['组外顶部      ', 'empty'],
  ['组外底部      ', 'empty'],
];

let pass = 0;
let fail = 0;
console.log('--- 断言 ---');
if (dirOk) {
  console.log('  ✓ 方向自检：下载组在 0 轴下方');
  pass++;
} else {
  console.log('  ✗ 方向自检失败');
  fail++;
}
for (const [label, expected] of cases) {
  const actual = pick(label);
  if (actual === expected) {
    console.log(`  ✓ ${label.trim()} → ${actual}`);
    pass++;
  } else {
    console.log(`  ✗ ${label.trim()} → 期望 ${expected}，实际 ${actual}`);
    fail++;
  }
}

console.log(`\n结果：通过 ${pass} / 失败 ${fail}`);
process.exit(fail === 0 ? 0 : 1);
