#!/usr/bin/env node
/**
 * 回放曲线质量验收（后端口径 + 前端过滤的联合检查）
 *
 * 目的：把「时序回放曲线必须平滑、无锯齿、分位非 0」这个验收点
 * 固化成可重复执行的脚本，而不是靠一次性的人工看图。
 *
 * 用法：
 *   node scripts/verify-replay.mjs [baseURL] [password] [taskID]
 *
 * 不传 taskID 时会自动找最近一个已停止的任务。
 *
 * 检查项：
 *   1. 采样点的 slave_id 已落库（不再是空串）
 *   2. 采样点按 slave 区分后，worker 的 actual_concurrency 序列单调无锯齿
 *   3. 采样点的 p50/p95/p99 非 0（后端已填延迟分位）
 *   4. ts 严格递增、无重复
 *   5. 采样点增量累加 == 任务汇总的 attempts_total（口径一致）
 *   6. monitor 角色的采样点分位为 0（它不压测）
 */

// 锯齿判据与前端过滤逻辑共用同一份实现（web/src/lib/replay.ts）。
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '..');
const { build } = await import(
  pathToFileURL(join(ROOT, 'web/node_modules/esbuild/lib/main.js')).href
);
const tmpDir = mkdtempSync(join(tmpdir(), 'afb-replay-'));
const modFile = join(tmpDir, 'replay.mjs');
await build({
  entryPoints: [join(ROOT, 'web/src/lib/replay.ts')],
  bundle: true,
  format: 'esm',
  platform: 'node',
  target: 'node18',
  outfile: modFile,
  logLevel: 'error',
});
const { hasSawtooth } = await import(pathToFileURL(modFile).href);
process.on('exit', () => {
  try { rmSync(tmpDir, { recursive: true, force: true }); } catch {}
});

const BASE = process.argv[2] || 'http://127.0.0.1:19300';
const PW = process.argv[3] || process.env.BENCH_PASSWORD || '';
const TASK_ID = process.argv[4] || '';

let pass = 0, fail = 0;
const ok = (m) => { console.log(`  ✓ ${m}`); pass++; };
const bad = (m) => { console.log(`  ✗ ${m}`); fail++; };

async function api(path, opts = {}) {
  const r = await fetch(BASE + path, {
    ...opts,
    headers: { 'Content-Type': 'application/json', ...(opts.headers || {}) },
  });
  if (!r.ok) throw new Error(`${path} → HTTP ${r.status}`);
  return r.json();
}

if (!PW) {
  console.error('需要 master 管理密码（参数或 BENCH_PASSWORD）');
  process.exit(2);
}

const login = await fetch(BASE + '/api/v1/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json' },
  body: JSON.stringify({ password: PW }),
});
if (!login.ok) {
  console.error(`登录失败 → HTTP ${login.status}`);
  process.exit(2);
}
const cookie = login.headers.getSetCookie?.()[0]?.split(';')[0] || '';
const H = { Cookie: cookie };

console.log('--- 回放曲线质量验收 ---');

// 找任务
let taskId = TASK_ID;
if (!taskId) {
  const tasks = await api('/api/v1/tasks', { headers: H });
  const stopped = tasks.filter((t) => t.status === 'stopped');
  if (!stopped.length) {
    console.error('没有已停止的任务可验收，请先跑一次压测');
    process.exit(1);
  }
  taskId = stopped[stopped.length - 1].id;
  console.log(`  (自动选用最近任务 ${taskId})`);
}

const samples = await api(`/api/v1/tasks/${taskId}/samples?limit=5000`, { headers: H });
const detail = await api(`/api/v1/tasks/${taskId}`, { headers: H });
const slaves = await api('/api/v1/slaves', { headers: H });

if (!Array.isArray(samples) || samples.length === 0) {
  console.error('该任务没有采样点');
  process.exit(1);
}
console.log(`  采样点 ${samples.length} 个`);

// 1. slave_id 已落库
const slaveIds = new Set(samples.map((s) => s.slave_id));
const emptyCount = samples.filter((s) => !s.slave_id).length;
if (emptyCount === 0 && slaveIds.size > 0) {
  ok(`slave_id 已落库（${slaveIds.size} 个 slave：${[...slaveIds].join(', ')}）`);
} else if (emptyCount === samples.length) {
  bad('slave_id 全为空 —— 后端未落库该字段');
} else {
  bad(`slave_id 部分为空（${emptyCount}/${samples.length}）`);
}

// 2. worker 的 actual 序列无锯齿
const roleOf = new Map(slaves.map((s) => [s.id, s.role]));
const workerIds = new Set(slaves.filter((s) => s.role !== 'monitor').map((s) => s.id));
const workerPoints = samples.filter((s) => workerIds.has(s.slave_id));
if (workerPoints.length < 3) {
  bad(`worker 采样点太少（${workerPoints.length}），无法判断锯齿`);
} else {
  // 锯齿的确切签名：**中途**从 0 反弹回非 0 —— 说明序列里混进了不属于
  // 本节点的采样点（monitor 的零值点与 worker 的压测点交错时的典型症状：
  // actual 呈 0/N 严格交替）。
  //
  // 判据用**共享实现** web/src/lib/replay.ts 的 hasSawtooth，
  // 三个脚本（前端过滤单测 / 本脚本 / 未来任何新增）用同一份定义，避免
  // 各写一套导致判据漂移。
  //
  // 三种不能误判的情况：
  //   ① 「回落幅度 > 1」—— 任务停止后并发单调收敛到 0，那是真实行为；
  //   ② 「非0→0」的单向收敛 —— 同上，不是锯齿；
  //   ③ **初始爬坡**（0,0,3,5,6,7,8,10…）—— 任务刚启动时并发从 0 爬升，
  //      也是真实行为。判据是「**在此之前已出现过非 0** 的 0→非0 反弹」，
  //      初始爬坡之前全是 0，因此不算锯齿。
  let alternations = 0, worst = '';
  for (const id of workerIds) {
    const seq = samples
      .filter((s) => s.slave_id === id)
      .sort((a, b) => Date.parse(a.ts) - Date.parse(b.ts))
      .map((s) => s.actual_concurrency ?? 0);
    if (hasSawtooth(seq)) {
      alternations++;
      worst = `${id}: ${seq.slice(0, 12).join(',')}…`;
    }
  }
  if (alternations === 0) {
    ok('worker 并发序列无锯齿（无「中途 0→非0 反弹」）');
  } else {
    bad(`worker 并发序列有 ${alternations} 处锯齿 —— monitor 的点未按 slave_id 过滤（${worst}）`);
  }
}

// 3. 延迟分位非 0
const withP95 = samples.filter((s) => (s.p95_ms ?? 0) > 0);
const workerP95 = samples.filter((s) => workerIds.has(s.slave_id) && (s.p95_ms ?? 0) > 0);
if (workerP95.length > 0) {
  ok(`worker 采样点的 p95 非 0（${workerP95.length}/${workerPoints.length} 个点有值）`);
} else {
  bad('worker 采样点的 p95 全为 0 —— 后端 appendPoint 未填延迟分位');
}

// 4. ts 严格递增、无重复
const ts = samples.map((s) => Date.parse(s.ts));
const strictlyIncreasing = ts.every((t, i) => i === 0 || t > ts[i - 1]);
const dup = new Set(ts).size !== ts.length;
if (strictlyIncreasing && !dup) ok('ts 严格递增，无重复时间戳');
else bad(`ts 异常：严格递增=${strictlyIncreasing} 存在重复=${dup}`);

// 5. 增量累加 == 汇总 attempts_total
const sumDelta = samples.reduce((a, s) => a + (s.attempts_total ?? 0), 0);
const summaryTotal = detail?.summary?.attempts_total;
if (typeof summaryTotal === 'number') {
  if (sumDelta === summaryTotal) {
    ok(`口径一致：采样点增量累加 ${sumDelta} == 汇总 attempts_total ${summaryTotal}`);
  } else {
    bad(`口径不一致：采样点增量累加 ${sumDelta} != 汇总 attempts_total ${summaryTotal}`);
  }
} else {
  bad('任务没有 summary（可能仍在运行）');
}

// 6. monitor 的分位为 0
const monitorPoints = samples.filter((s) => roleOf.get(s.slave_id) === 'monitor');
if (monitorPoints.length === 0) {
  ok('该任务无 monitor 采样点（未部署 monitor 节点）');
} else {
  const badP = monitorPoints.filter((s) => (s.p95_ms ?? 0) > 0);
  if (badP.length === 0) ok(`monitor 的 ${monitorPoints.length} 个采样点分位均为 0（它不压测）`);
  else bad(`monitor 的采样点里有 ${badP.length} 个分位非 0`);
}

console.log(`\n结果：通过 ${pass} / 失败 ${fail}`);
process.exit(fail === 0 ? 0 : 1);
