#!/usr/bin/env node
// 前端构建脚本：esbuild 打包 React 应用，产物落到 ../internal/webui/dist。
//
//   node build.mjs            生产构建（压缩 + 代码分割）
//   node build.mjs --watch    开发监听
//
// 产物约定（与 internal/webui 的 go:embed 机制配套）：
//   app.js          入口（ES module，动态 import 拉取页面 chunk）
//   app.css         全局样式（所有 CSS 都在入口引入，避免异步 chunk 的 CSS 不会被浏览器加载）
//   chunks/*.js     按页面分割的异步 chunk
//   index.html      引用上面两个文件
//
// 为什么要代码分割：ECharts 体积可观，而登录页、总览页、报告页各自需要的
// 图表能力不同；按页分割后首屏只下载当前页面所需的代码。
import * as esbuild from 'esbuild';
import { readFileSync, writeFileSync, mkdirSync, rmSync, readdirSync, cpSync, copyFileSync, existsSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const outDir = resolve(here, '../internal/webui/dist');
const watch = process.argv.includes('--watch');
const dev = watch || process.env.NODE_ENV === 'development';

mkdirSync(outDir, { recursive: true });

// 清掉上一次构建的产物。
// 必需：代码分割产出的 chunk 文件名带内容哈希，改一行代码就会换名字；
// 若不清目录，旧 chunk 会一直残留在 dist/ 里（既污染 go:embed 的体积，
// 也可能让浏览器命中过期缓存）。
function cleanOutDir() {
  for (const entry of readdirSync(outDir, { withFileTypes: true })) {
    // .gitkeep 与 index.html 由仓库维护，不动。
    if (entry.name === '.gitkeep') {
      continue;
    }
    rmSync(resolve(outDir, entry.name), { recursive: true, force: true });
  }
}

/** @type {import('esbuild').BuildOptions} */
const options = {
  entryPoints: { app: resolve(here, 'src/main.tsx') },
  bundle: true,
  // 代码分割需要 ES module 格式；动态 import 由 React.lazy 触发。
  format: 'esm',
  splitting: true,
  outdir: outDir,
  // 产物名固定，便于 Go 侧 embed 与路由引用。
  entryNames: '[name]',
  chunkNames: 'chunks/[name]-[hash]',
  assetNames: 'assets/[name]-[hash]',
  target: ['es2020'],
  jsx: 'automatic',
  minify: !dev,
  sourcemap: false,
  loader: { '.png': 'file', '.svg': 'file' },
  define: { 'process.env.NODE_ENV': JSON.stringify(dev ? 'development' : 'production') },
  logLevel: 'info',
};

// 拷贝 public/ 下的静态资源（favicon、品牌图标）到产物目录。
//
// go:embed 只认 dist 目录，所以这些文件必须真的落进去，不能只在 web/public
// 里放一份——否则二进制里没有 favicon，浏览器会拿到 404。
function copyPublic() {
  const pub = resolve(here, 'public');
  if (existsSync(pub)) {
    cpSync(pub, outDir, { recursive: true });
  }
}

// index.html 模板：把构建产物引用注入 <head>。
function copyECharts() {
  copyFileSync(resolve(here, 'node_modules/echarts/dist/echarts.min.js'), resolve(outDir, 'echarts.min.js'));
}

function buildHtml() {
  const template = readFileSync(resolve(here, 'src/index.html'), 'utf8');
  const html = template
    .replace('<!--CSS-->', '<link rel="stylesheet" href="/app.css" />')
    .replace('<!--JS-->', '<script type="module" src="/app.js"></script>');
  writeFileSync(resolve(outDir, 'index.html'), html, 'utf8');
}

if (watch) {
  const ctx = await esbuild.context(options);
  await ctx.watch();
  copyPublic();
  copyECharts();
  buildHtml();
  console.log('[web] 监听构建中，产物目录：', outDir);
} else {
  cleanOutDir();
  await esbuild.build(options);
  copyPublic();
  copyECharts();
  buildHtml();
  console.log('[web] 构建完成，产物目录：', outDir);
}
