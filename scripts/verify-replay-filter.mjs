#!/usr/bin/env node
/**
 * 回放聚合逻辑的单元验证（纯函数，无需浏览器）。
 *
 * 验证**跨 slave 聚合**的正确性 —— 这是回放最容易出错的地方：
 *   采样点是「每个 slave 一条」，直接当序列点画会把**单 slave 的配额**
 *   当成总量（9 个 slave 各 10 → 显示 10 而非 90）。
 *
 * 覆盖的用例：
 *   1. 同一时刻多个 slave 的采样点被合并成一个聚合点，并发/带宽**求和**；
 *   2. 延迟分位**取最大值**（分位数不可加）；
 *   3. monitor 节点归入监控侧，不参与压测侧求和；
 *   4. 老数据（无 slave_id）走启发式兜底；
 *   5. 锯齿判定：合法收敛不算锯齿，真正的反弹才算。
 *
 * 用法：node scripts/verify-replay-filter.mjs
 */
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '..');
const WEB = join(ROOT, 'web');

// esbuild 装在 web/node_modules 下，从那里解析。
const { build } = await import(
  pathToFileURL(join(WEB, 'node_modules/esbuild/lib/main.js')).href
);

/** 打包生产源码供断言（避免另写一份逻辑，测的就是真代码）。 */
async function loadModule() {
  const dir = mkdtempSync(join(tmpdir(), 'afb-replay-'));
  const outfile = join(dir, 'mod.mjs');
  await build({
    entryPoints: [join(WEB, 'src/lib/replay.ts')],
    bundle: true,
    format: 'esm',
    platform: 'node',
    target: 'node18',
    outfile,
    logLevel: 'error',
  });
  const mod = await import(pathToFileURL(outfile).href);
  return { mod, cleanup: () => rmSync(dir, { recursive: true, force: true }) };
}

const { mod, cleanup } = await loadModule();
const { buildReplay, hasSawtooth } = mod;

let pass = 0;
let fail = 0;
function assert(cond, label, detail) {
  if (cond) {
    pass++;
    console.log(`  ✓ ${label}${detail ? '  ' + detail : ''}`);
  } else {
    fail++;
    console.log(`  ✗ ${label}${detail ? '  ' + detail : ''}`);
  }
}

/** 构造一个采样点。 */
function row(o) {
  return {
    task_id: 't1',
    slave_id: '',
    ts: '2026-01-01T00:00:00Z',
    target_concurrency: 0,
    actual_concurrency: 0,
    attempts_total: 0,
    attempts_failed: 0,
    completed_ok: 0,
    upload_bps: 0,
    download_bps: 0,
    cpu_percent: 0,
    mem_used_bytes: 0,
    disk_read_bps: 0,
    disk_write_bps: 0,
    nic_rx_bps: 0,
    nic_tx_bps: 0,
    p50_ms: 0,
    p95_ms: 0,
    p99_ms: 0,
    limit_reason: '',
    ...o,
  };
}

const roles = new Map([
  ['worker-1', 'worker'],
  ['worker-2', 'worker'],
  ['worker-3', 'worker'],
  ['mon-1', 'monitor'],
]);

console.log('--- 用例 1：跨 slave 聚合（核心修复）---');
{
  // 同一时刻 3 个压测节点各上报一次：目标各 10，实际各 8。
  const rows = [
    row({ slave_id: 'worker-1', ts: '2026-01-01T00:00:00Z', target_concurrency: 10, actual_concurrency: 8, upload_bps: 3e9, p95_ms: 20 }),
    row({ slave_id: 'worker-2', ts: '2026-01-01T00:00:00Z', target_concurrency: 10, actual_concurrency: 8, upload_bps: 2e9, p95_ms: 30 }),
    row({ slave_id: 'worker-3', ts: '2026-01-01T00:00:00Z', target_concurrency: 10, actual_concurrency: 8, upload_bps: 1e9, p95_ms: 25 }),
  ];
  const r = buildReplay(rows, (id) => roles.get(id));
  assert(r.worker.length === 1, '同一时刻的 3 个采样点合并成 1 个聚合点', `实际 ${r.worker.length}`);
  assert(r.worker[0].target === 30, '目标并发求和 = 30（不是单 slave 的 10）', `实际 ${r.worker[0].target}`);
  assert(r.worker[0].actual === 24, '实际并发求和 = 24', `实际 ${r.worker[0].actual}`);
  assert(r.worker[0].up === 6e9, '上传带宽求和 = 6 Gbit/s', `实际 ${r.worker[0].up}`);
  assert(r.worker[0].p95 === 30, '延迟分位取组内最大值 = 30（分位数不可加）', `实际 ${r.worker[0].p95}`);
}

console.log('\n--- 用例 2：monitor 归入监控侧，不污染压测侧 ---');
{
  const rows = [
    row({ slave_id: 'worker-1', actual_concurrency: 8, upload_bps: 3e9 }),
    row({
      slave_id: 'mon-1',
      cpu_percent: 42,
      mem_used_bytes: 1024,
      disk_read_bps: 1234,
      disk_write_bps: 567,
    }),
  ];
  const r = buildReplay(rows, (id) => roles.get(id));
  assert(r.worker.length === 1, '压测侧只含 worker', `实际 ${r.worker.length}`);
  assert(r.worker[0].actual === 8, 'monitor 的零值未把压测并发拉低', `实际 ${r.worker[0].actual}`);
  assert(r.monitor.length === 1, '监控侧含 monitor 采样点', `实际 ${r.monitor.length}`);
  assert(r.monitor[0].cpu === 42, 'monitor 的 CPU 指标被采集', `实际 ${r.monitor[0].cpu}`);
  assert(r.monitor[0].memUsed === 1024, 'monitor 的内存指标被采集', `实际 ${r.monitor[0].memUsed}`);
  // 回归：磁盘速率在 sample 顶层列（不是 os_detail），曾被漏读导致历史曲线恒为 0。
  assert(r.monitor[0].diskRead === 1234, 'monitor 磁盘读速率取自顶层列', `实际 ${r.monitor[0].diskRead}`);
  assert(r.monitor[0].diskWrite === 567, 'monitor 磁盘写速率取自顶层列', `实际 ${r.monitor[0].diskWrite}`);
}

console.log('\n--- 用例 3：多个时刻各自聚合 ---');
{
  const rows = [
    row({ slave_id: 'worker-1', ts: '2026-01-01T00:00:00Z', actual_concurrency: 8 }),
    row({ slave_id: 'worker-2', ts: '2026-01-01T00:00:00Z', actual_concurrency: 8 }),
    row({ slave_id: 'worker-1', ts: '2026-01-01T00:00:10Z', actual_concurrency: 10 }),
    row({ slave_id: 'worker-2', ts: '2026-01-01T00:00:10Z', actual_concurrency: 10 }),
  ];
  const r = buildReplay(rows, (id) => roles.get(id));
  assert(r.worker.length === 2, '两个时刻 → 2 个聚合点', `实际 ${r.worker.length}`);
  assert(r.worker[0].actual === 16 && r.worker[1].actual === 20, '各时刻并发分别为 16 / 20');
  assert(r.worker[0].ts < r.worker[1].ts, '按时间升序');
}

console.log('\n--- 用例 4：老数据（无 slave_id）走启发式兜底 ---');
{
  const rows = [
    row({ slave_id: '', actual_concurrency: 8, upload_bps: 5e9, attempts_total: 100 }),
    row({ slave_id: '', actual_concurrency: 0, upload_bps: 0, attempts_total: 0 }),
  ];
  const r = buildReplay(rows, (id) => roles.get(id));
  assert(r.worker.length === 1, '零负载点被丢弃', `实际 ${r.worker.length}`);
  assert(r.skipped === 1, '计入启发式丢弃计数', `实际 ${r.skipped}`);
  assert(r.exact === false, '标记为非精确筛选');
}

console.log('\n--- 用例 5：角色未知（slave 已下线）保留数据 ---');
{
  const rows = [
    row({ slave_id: 'gone-1', actual_concurrency: 7, upload_bps: 3e9, attempts_total: 50 }),
    row({ slave_id: 'mon-1', actual_concurrency: 0, attempts_total: 0 }),
  ];
  const r = buildReplay(rows, (id) => roles.get(id));
  assert(r.worker.length === 1, '未知角色的采样点被保留', `实际 ${r.worker.length}`);
  assert(r.worker[0].actual === 7, '保留的是那个下线 slave 的并发');
}

console.log('\n--- 用例 6：锯齿判定 ---');
{
  const legit = [8, 8, 5, 1, 0, 0];
  assert(!hasSawtooth(legit), '单调收敛到 0 不被判为锯齿');
  const bounce = [8, 0, 8, 0, 8];
  assert(hasSawtooth(bounce), '「0 → 非 0 反弹」被识别为锯齿');
  const ramp = [0, 0, 3, 5, 8, 10];
  assert(!hasSawtooth(ramp), '初始爬坡不算锯齿');
}

console.log('\n--- 用例 7：多 monitor 节点（求和 + 节点数）---');
{
  const rows = [
    row({ slave_id: 'mon-1', cpu_percent: 40, disk_read_bps: 100, mem_used_bytes: 1024 }),
    row({ slave_id: 'mon-2', cpu_percent: 60, disk_read_bps: 300, mem_used_bytes: 2048 }),
  ];
  const r = buildReplay(rows, (id) => (id === 'mon-1' || id === 'mon-2' ? 'monitor' : undefined));
  assert(r.monitor.length === 1, '同一时刻两个 monitor 合并成一个聚合点');
  assert(r.monitor[0].nodes === 2, '记录参与聚合的节点数 = 2', `实际 ${r.monitor[0].nodes}`);
  assert(r.monitor[0].cpu === 100, 'CPU 先求和 = 100');
  assert(r.monitor[0].diskRead === 400, '磁盘读速率求和 = 400');
  assert(r.monitor[0].memUsed === 3072, '内存已用求和 = 3072');
  assert(r.monitorNodes.length === 2, '保留两个 monitor 节点各自的实际序列', `实际 ${r.monitorNodes.length}`);
  assert(r.monitorNodes[0].cpu[0] === 40, 'mon-1 CPU 实际值 = 40', `实际 ${r.monitorNodes[0].cpu[0]}`);
  assert(r.monitorNodes[1].cpu[0] === 60, 'mon-2 CPU 实际值 = 60', `实际 ${r.monitorNodes[1].cpu[0]}`);
}

console.log('\n--- 用例 8：同一秒内不同毫秒的上报合并 ---');
{
  const rows = [
    row({ slave_id: 'worker-1', ts: '2026-01-01T00:00:00.100Z', target_concurrency: 10, actual_concurrency: 8, upload_bps: 3e9 }),
    row({ slave_id: 'worker-2', ts: '2026-01-01T00:00:00.900Z', target_concurrency: 10, actual_concurrency: 8, upload_bps: 2e9 }),
  ];
  const r = buildReplay(rows, (id) => roles.get(id));
  assert(r.worker.length === 1, '同一秒内两个 slave 合并成 1 个点（而不是各画各的）', `实际 ${r.worker.length}`);
  assert(r.worker[0].target === 20, '目标并发按秒汇总 = 20', `实际 ${r.worker[0].target}`);
  assert(r.worker[0].actual === 16, '实际并发按秒汇总 = 16', `实际 ${r.worker[0].actual}`);
  assert(r.worker[0].up === 5e9, '上传带宽按秒汇总 = 5 Gbit/s', `实际 ${r.worker[0].up}`);
}

console.log('\n--- 用例 9：全局分位优先于 per-slave 最大值 ---');
{
  const rows = [
    row({ slave_id: 'worker-1', p95_ms: 100, global_p95_ms: 90, actual_concurrency: 8 }),
    row({ slave_id: 'worker-2', p95_ms: 120, global_p95_ms: 90, actual_concurrency: 8 }),
  ];
  const r = buildReplay(rows, (id) => roles.get(id));
  assert(r.worker.length === 1, '同一秒合并成 1 个点', `实际 ${r.worker.length}`);
  assert(r.worker[0].globalP95 === 90, '使用全局 p95 = 90（而不是 per-slave 最大值 120）', `实际 ${r.worker[0].globalP95}`);
  assert(r.worker[0].p95 === 120, 'per-slave 最大值仍保留用于旧数据兜底', `实际 ${r.worker[0].p95}`);
}

console.log('\n--- 用例 10：空输入 ---');
{
  const r = buildReplay([], () => undefined);
  assert(r.worker.length === 0 && r.monitor.length === 0, '空输入不报错');
  assert(r.skipped === 0, '空输入无丢弃计数');
}

console.log(`\n结果：通过 ${pass} / 失败 ${fail}`);
cleanup();
process.exit(fail === 0 ? 0 : 1);
