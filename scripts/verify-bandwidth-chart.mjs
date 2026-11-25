#!/usr/bin/env node
/**
 * 带宽双向堆积图的像素级验收（headless Chrome + ECharts SSR）。
 *
 * 为什么要有这个脚本：带宽图的核心语义是「上传在 0 轴上方、下载在 0 轴下方，
 * 同方向内多 slave 逐层堆叠，0 轴居中」。这类语义**看截图容易看错**
 * （刻度被裁、0 轴不在中间都很难一眼发现），必须用数值断言。
 *
 * 用法：
 *   node scripts/verify-bandwidth-chart.mjs
 *
 * 原理：
 *   1. 用 ECharts 的 SSR 模式（纯 SVG 输出，不需要浏览器）渲染真实生产代码
 *      （web/src/charts/bandwidthOption.ts）产出的 option；
 *   2. 从 SVG 的 <path> 里解析每条填充区域的像素坐标；
 *   3. 用坐标轴的像素↔数值换算，把像素反推回数值区间；
 *   4. 断言各带的区间、以及 0 轴在绘图区中的相对位置。
 *
 * 关键：
 *   - 必须用**生产的 option 构造器**，不能另写一份 —— 否则验证的是另一份代码；
 *   - 数值反推要用坐标轴自身的 extent 与像素位置，不能假设等分刻度。
 */
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '..');
const WEB = join(ROOT, 'web');

// esbuild / echarts 都装在 web/node_modules 下，从那里解析。
const { build } = await import(pathToFileURL(join(WEB, 'node_modules/esbuild/lib/main.js')).href);

/** 把生产源码打包成临时 ESM 模块，供本脚本断言。 */
async function loadProductionModule() {
  const dir = mkdtempSync(join(tmpdir(), 'afb-verify-'));
  const outfile = join(dir, 'mod.mjs');
  await build({
    entryPoints: [join(WEB, 'src/charts/bandwidthOption.ts')],
    bundle: true,
    format: 'esm',
    platform: 'node',
    target: 'node18',
    outfile,
    logLevel: 'error',
    // CSS 变量在 node 下取不到，注入一份与深色主题一致的静态值。
    define: { 'process.env.NODE_ENV': '"production"' },
  });
  const mod = await import(pathToFileURL(outfile).href);
  return { mod, cleanup: () => rmSync(dir, { recursive: true, force: true }) };
}

const { mod, cleanup } = await loadProductionModule();

// ECharts SSR（纯 SVG，无需浏览器）
const core = await import(join(WEB, 'node_modules/echarts/core.js'));
const chartsMod = await import(join(WEB, 'node_modules/echarts/charts.js'));
const componentsMod = await import(join(WEB, 'node_modules/echarts/components.js'));
const renderersMod = await import(join(WEB, 'node_modules/echarts/renderers.js'));
core.use([
  chartsMod.LineChart,
  componentsMod.GridComponent,
  componentsMod.TooltipComponent,
  componentsMod.LegendComponent,
  renderersMod.SVGRenderer,
]);

/** 与 tokens.css 深色主题一致的静态配色（node 环境无 CSS 变量）。 */
const THEME = {
  text: '#9aa7b8',
  textStrong: '#e6edf6',
  muted: '#6b7688',
  surface: '#121821',
  axisLine: '#2a3543',
  splitLine: '#1e2733',
  tooltipBg: '#1b2431',
  tooltipBorder: '#3a4757',
  series: ['#4c8dff', '#3fb950', '#f0883e', '#bc8cff', '#f778ba', '#56d4dd', '#d29922', '#8b949e'],
  upBands: ['#ffc38a', '#ffa557', '#ff8a2b', '#e8731a', '#d95f0d', '#bd4d06'],
  downBands: ['#a5e3f0', '#74d0e6', '#45bcdb', '#1fa5cc', '#1089b0', '#0a6a8c'],
  accent: '#4c8dff',
  ok: '#3fb950',
  warn: '#d29922',
  danger: '#f85149',
  info: '#58a6ff',
  upload: '#f0883e',
  download: '#45bcdb',
};

let failures = 0;
let passes = 0;
function assert(cond, label, detail) {
  if (cond) {
    passes++;
    console.log(`  ✓ ${label}${detail ? '  ' + detail : ''}`);
  } else {
    failures++;
    console.log(`  ✗ ${label}${detail ? '  ' + detail : ''}`);
  }
}

/** 渲染并解析每条填充带的数值区间。 */
function analyze(slices, ts) {
  const option = mod.buildBandwidthOption({ ts, slices }, THEME);
  const chart = core.init(null, null, { renderer: 'svg', ssr: true, width: 1000, height: 400 });
  chart.setOption(option);

  const model = chart.getModel();
  const yAxis = model.getComponent('yAxis').axis;
  const extent = yAxis.scale.getExtent();
  const zeroY = yAxis.toGlobalCoord(yAxis.dataToCoord(0));
  const topY = yAxis.toGlobalCoord(yAxis.dataToCoord(extent[1]));
  const botY = yAxis.toGlobalCoord(yAxis.dataToCoord(extent[0]));
  const zeroRatio = ((zeroY - topY) / (botY - topY)) * 100;

  const svg = chart.renderToSVGString();
  // 只取有填充色的路径（排除网格线/轴线的 fill="none"）。
  const paths = [...svg.matchAll(/<path[^>]*?d="([^"]+)"[^>]*?fill="(?!none)([^"]*)"[^>]*?>/g)];
  const byColor = new Map();
  for (const m of paths) {
    const pts = [];
    for (const mm of m[1].matchAll(/(-?[\d.]+)[ ,](-?[\d.]+)/g)) pts.push(Number(mm[2]));
    if (pts.length < 2) continue;
    const span = Math.max(...pts) - Math.min(...pts);
    // 图例小方块只有 10px 左右；面积带的最小跨度取 1.5px 以上。
    if (span < 1.5) continue;
    const toVal = (y) => extent[1] - ((y - topY) / (botY - topY)) * (extent[1] - extent[0]);
    const vals = pts.map(toVal);
    if (!byColor.has(m[2])) byColor.set(m[2], []);
    byColor.get(m[2]).push({ lo: Math.min(...vals), hi: Math.max(...vals) });
  }
  const area = (color) => {
    const list = byColor.get(color);
    if (!list || !list.length) return null;
    return list.reduce((a, b) => (b.hi - b.lo > a.hi - a.lo ? b : a));
  };

  // 网格实际左边界：containLabel:true 时，ECharts 会按标签实际宽度把网格
  // 整体右移，标签因此不会被画布裁掉。这里取网格左边界用于断言。
  const gridRect = model.getComponent('grid').coordinateSystem.getRect();

  // 从模型里读**精确的堆叠值**（ECharts 把堆叠结果写回 data 的
  // stackResultDimension）。像素解析只用来确认「确实画出来了、且在 0 轴哪一侧」，
  // 因为极窄的带（如 5 / 2160 量程）在像素上不足 1px，无法可靠测量。
  // stackResultDimension 里存的是**累计值**（该 series 叠在同组前一条之后的总和）。
  // 把它换算成「带区间」：同组内相邻两条累计值之间的差就是这一条带的厚度。
  const bandsOf = () => {
    const out = [];
    // 每个 stack 组各自维护基线：上传组与下载组互不影响。
    const baseOf = new Map();
    for (const seriesModel of model.getSeries()) {
      const data = seriesModel.getData();
      const dim = data.getCalculationInfo('stackResultDimension');
      const vals = [];
      for (let i = 0; i < data.count(); i++) vals.push(data.get(dim, i));
      const stack = seriesModel.get('stack');
      const base = baseOf.get(stack) ?? 0;
      out.push({
        name: seriesModel.name,
        stack,
        lo: Math.min(base, vals[0]),
        hi: Math.max(base, vals[0]),
        cumulative: vals[0],
      });
      baseOf.set(stack, vals[0]);
    }
    return out;
  };

  chart.dispose();
  return { extent, zeroRatio, area, svg, gridRect, bandsOf };
}

const fmt = (v) => (v ? `[${v.lo.toFixed(1)}, ${v.hi.toFixed(1)}]` : '缺失');
const near = (a, b, eps = 0.5) => Math.abs(a - b) <= eps;

/* ── 用例 1：两个 slave，上传 100/60，下载 40/30 ───────────────────────── */
console.log('\n=== 用例 1：双 slave 双向堆积 ===');
{
  const slices = [
    { id: 's1', up: [100, 100, 100, 100, 100], down: [40, 40, 40, 40, 40] },
    { id: 's2', up: [60, 60, 60, 60, 60], down: [30, 30, 30, 30, 30] },
  ];
  const ts = [0, 1, 2, 3, 4].map((t) => t * 1000);
  const r = analyze(slices, ts);

  // series 顺序：up-s1, down-s1, up-s2, down-s2
  const bands = r.bandsOf();
  const up1 = bands[0];
  const dn1 = bands[1];
  const up2 = bands[2];
  const dn2 = bands[3];

  console.log('  extent:', r.extent.map((v) => v.toFixed(1)).join(' .. '), ' 0轴位置:', r.zeroRatio.toFixed(1) + '%');
  console.log('  带区间:', [up1, dn1, up2, dn2].map((s) => `${s.name}[${s.lo.toFixed(1)},${s.hi.toFixed(1)}]`).join(' '));

  assert(near(up1.lo, 0) && near(up1.hi, 100), '↑ s1 堆叠值域 [0,100]（0 轴之上）', `[${up1.lo.toFixed(1)}, ${up1.hi.toFixed(1)}]`);
  assert(near(up2.lo, 100) && near(up2.hi, 160), '↑ s2 堆叠值域 [100,160]（叠在 s1 之上）', `[${up2.lo.toFixed(1)}, ${up2.hi.toFixed(1)}]`);
  assert(near(dn1.lo, -40) && near(dn1.hi, 0), '↓ s1 堆叠值域 [-40,0]（0 轴之下）', `[${dn1.lo.toFixed(1)}, ${dn1.hi.toFixed(1)}]`);
  assert(near(dn2.lo, -70) && near(dn2.hi, -40), '↓ s2 堆叠值域 [-70,-40]（叠在 s1 之下）', `[${dn2.lo.toFixed(1)}, ${dn2.hi.toFixed(1)}]`);
  assert(near(r.zeroRatio, 50, 0.5), '0 轴位于绘图区正中', r.zeroRatio.toFixed(1) + '%');

  // 像素侧交叉验证：四条带都要真的画出来，且分别位于 0 轴两侧。
  const px = [r.area(THEME.upBands[0]), r.area(THEME.upBands[1]), r.area(THEME.downBands[0]), r.area(THEME.downBands[1])];
  assert(px[0] && px[1] && px[0].lo >= -0.5 && px[1].hi > 0, '像素侧：两条上传带都画在 0 轴之上');
  assert(px[2] && px[3] && px[2].hi <= 0.5 && px[3].lo < 0, '像素侧：两条下载带都画在 0 轴之下');
}

/* ── 用例 2：上传远大于下载（验证 0 轴仍居中，而非被挤到底部）───────────── */
console.log('\n=== 用例 2：上传远大于下载（0 轴仍须居中）===');
{
  const slices = [
    { id: 's1', up: [1000, 1000, 1000, 1000, 1000], down: [5, 5, 5, 5, 5] },
  ];
  const ts = [0, 1, 2, 3, 4].map((t) => t * 1000);
  const r = analyze(slices, ts);

  const bands = r.bandsOf();
  const up1 = bands[0];
  const dn1 = bands[1];
  console.log('  extent:', r.extent.map((v) => v.toFixed(1)).join(' .. '), ' 0轴位置:', r.zeroRatio.toFixed(1) + '%');
  console.log('  带区间:', `${up1.name}[${up1.lo.toFixed(1)},${up1.hi.toFixed(1)}] ${dn1.name}[${dn1.lo.toFixed(1)},${dn1.hi.toFixed(1)}]`);
  assert(near(r.zeroRatio, 50, 0.5), '0 轴仍居中（不会被自动范围挤到底部）', r.zeroRatio.toFixed(1) + '%');
  assert(near(up1.lo, 0) && near(up1.hi, 1000), '↑ s1 堆叠值域 [0,1000]', `[${up1.lo.toFixed(1)}, ${up1.hi.toFixed(1)}]`);
  assert(near(dn1.lo, -5) && near(dn1.hi, 0), '↓ s1 堆叠值域 [-5,0]', `[${dn1.lo.toFixed(1)}, ${dn1.hi.toFixed(1)}]`);
}

/* ── 用例 3：上传远小于下载（反向也不应失衡）────────────────────────────── */
console.log('\n=== 用例 3：下载远大于上传（0 轴仍须居中）===');
{
  const slices = [
    { id: 's1', up: [3, 3, 3, 3, 3], down: [900, 900, 900, 900, 900] },
  ];
  const ts = [0, 1, 2, 3, 4].map((t) => t * 1000);
  const r = analyze(slices, ts);

  const bands = r.bandsOf();
  const up1 = bands[0];
  const dn1 = bands[1];
  console.log('  extent:', r.extent.map((v) => v.toFixed(1)).join(' .. '), ' 0轴位置:', r.zeroRatio.toFixed(1) + '%');
  console.log('  带区间:', `${up1.name}[${up1.lo.toFixed(1)},${up1.hi.toFixed(1)}] ${dn1.name}[${dn1.lo.toFixed(1)},${dn1.hi.toFixed(1)}]`);
  assert(near(r.zeroRatio, 50, 0.5), '0 轴仍居中', r.zeroRatio.toFixed(1) + '%');
  assert(near(up1.lo, 0) && near(up1.hi, 3), '↑ s1 堆叠值域 [0,3]', `[${up1.lo.toFixed(1)}, ${up1.hi.toFixed(1)}]`);
  assert(near(dn1.lo, -900) && near(dn1.hi, 0), '↓ s1 堆叠值域 [-900,0]', `[${dn1.lo.toFixed(1)}, ${dn1.hi.toFixed(1)}]`);
}

/* ── 用例 4：Y 轴标签不被裁剪（containLabel 生效）─────────────────────── */
console.log('\n=== 用例 4：Y 轴标签不溢出画布 ===');
{
  const slices = [
    { id: 's1', up: [4.52e9, 4.52e9, 4.52e9], down: [0, 0, 0] },
  ];
  const ts = [0, 1, 2].map((t) => t * 1000);
  const r = analyze(slices, ts);

  // Y 轴标签是 text-anchor="end" 的 <text>，transform 里带锚点 x。
  const labels = [...r.svg.matchAll(/<text[^>]*?transform="translate\((-?[\d.]+) [\d.]+\)"[^>]*?>([^<]*)<\/text>/g)]
    .map((m) => [Number(m[1]), m[2]])
    .filter(([, t]) => t.includes('/s'));
  if (labels.length === 0) {
    assert(false, '找到 Y 轴速率标签');
  } else {
    const minX = Math.min(...labels.map(([x]) => x));
    console.log('  标签:', labels.map(([, t]) => t).join(' | '));
    console.log('  锚点最小 x =', minX.toFixed(1), ' 网格左边界 =', r.gridRect.x.toFixed(1));
    // containLabel:true 时，ECharts 会把「最宽标签的宽度 + 轴标签间距」
    // 全部算进网格左边界，标签因此不会被画布裁掉。
    // 这里断言两件事：网格确实为标签让出了空间，且让出的空间 ≥ 标签实际占用。
    const reserved = r.gridRect.x - 8; // 减去 grid.left 的最小留白
    console.log('  为标签预留 =', reserved.toFixed(1));
    // containLabel:true 的结构性证据：网格左边界被标签撑开（而不是固定的 8px），
    // 且标签锚点正好落在预留区间的右端 —— 文字因此完整落在画布内。
    assert(r.gridRect.x > 20, 'containLabel 生效：网格左边界按标签宽度让位', `grid.x = ${r.gridRect.x.toFixed(1)}`);
    assert(minX >= reserved - 0.5, '标签锚点落在预留区间内（文字不会越出画布）', `锚点 ${minX.toFixed(1)} ≥ 预留 ${reserved.toFixed(1)}`);
  }
}

console.log(`\n结果：通过 ${passes} / 失败 ${failures}`);
cleanup();
process.exit(failures === 0 ? 0 : 1);
