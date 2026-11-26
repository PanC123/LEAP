/**
 * 格式化工具：把后端原始数值转成运维控制台可读的形式。
 *
 * 单位口径（与后端一致，commit d85b7e7 起统一）：
 *   - 所有 `_bps` 字段（upload_bps / download_bps / nic_*_bps / disk_*_bps /
 *     upload_bps / download_bps / total_bps）一律是 **bit/s**，
 *     与带宽上限（bandwidth_limit_bps）同量纲，可直接比较；
 *   - `bytes_uploaded` / `bytes_downloaded` 一类的**字节累计量**仍是字节。
 * 前端所有速率展示统一走 formatRate（bit/s 口径），字节累计量走 formatBytes。
 */

/** BYTES_UNITS 是字节数的进位单位（二进制）。 */
const BYTES_UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];

/** BITS_UNITS 是速率的进位单位（十进制，与 bit/s 定义一致）。 */
const BITS_UNITS = ['bit/s', 'Kbit/s', 'Mbit/s', 'Gbit/s', 'Tbit/s'];

/** formatBytes 把字节数格式化为易读形式，如 1.5 MiB。 */
export function formatBytes(bytes: number, digits = 1): string {
  if (!Number.isFinite(bytes) || bytes === 0) {
    return '0 B';
  }
  const sign = bytes < 0 ? '-' : '';
  let value = Math.abs(bytes);
  let idx = 0;
  while (value >= 1024 && idx < BYTES_UNITS.length - 1) {
    value /= 1024;
    idx += 1;
  }
  const d = value >= 100 || idx === 0 ? 0 : digits;
  return `${sign}${value.toFixed(d)} ${BYTES_UNITS[idx]}`;
}

/**
 * formatRate 把速率格式化为可读形式，如 12.4 Mbit/s。
 *
 * 入参单位是 **bit/s**（后端所有 _bps 字段的口径）。
 */
export function formatRate(bitsPerSec: number): string {
  if (!Number.isFinite(bitsPerSec) || bitsPerSec === 0) {
    return '0 bit/s';
  }
  const sign = bitsPerSec < 0 ? '-' : '';
  let value = Math.abs(bitsPerSec);
  let idx = 0;
  while (value >= 1000 && idx < BITS_UNITS.length - 1) {
    value /= 1000;
    idx += 1;
  }
  const d = value >= 100 || idx === 0 ? 0 : 2;
  return `${sign}${value.toFixed(d)} ${BITS_UNITS[idx]}`;
}

/**
 * formatBits 把比特/秒格式化为速率，如 1.20 Gbit/s。
 *
 * 与 formatRate 同口径，保留是为了语义明确（带宽上限本身就是 bit/s）。
 */
export function formatBits(bitsPerSec: number): string {
  return formatRate(bitsPerSec);
}

/** formatNumber 按千分位格式化整数。 */
export function formatNumber(n: number): string {
  if (!Number.isFinite(n)) {
    return '—';
  }
  return n.toLocaleString('zh-CN');
}

/** formatMs 格式化毫秒数（延迟）。 */
export function formatMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) {
    return '—';
  }
  if (ms >= 1000) {
    return `${(ms / 1000).toFixed(2)} s`;
  }
  if (ms >= 100) {
    return `${ms.toFixed(0)} ms`;
  }
  return `${ms.toFixed(1)} ms`;
}

/** formatDuration 把秒数格式化为 1m23s / 23.4s。 */
export function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) {
    return '—';
  }
  const total = Math.floor(seconds);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (h > 0) {
    return `${h}h ${m}m ${s}s`;
  }
  if (m > 0) {
    return `${m}m ${s}s`;
  }
  return `${seconds.toFixed(1)}s`;
}

/** formatPercent 把比率格式化为百分比文本。 */
export function formatPercent(ratio: number, digits = 1): string {
  if (!Number.isFinite(ratio)) {
    return '—';
  }
  return `${(ratio * 100).toFixed(digits)}%`;
}

/** failRatio 计算失败率（失败 / 总尝试）。 */
export function failRatio(failed: number, total: number): number {
  if (!total || total <= 0) {
    return 0;
  }
  return failed / total;
}

/** formatTime 把 RFC3339 时间格式化为本地时间。 */
export function formatTime(raw: string | null | undefined): string {
  if (!raw) {
    return '—';
  }
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) {
    return raw;
  }
  return d.toLocaleString('zh-CN', { hour12: false });
}

/** formatClock 把 RFC3339 时间格式化为 HH:MM:SS。 */
export function formatClock(raw: string | null | undefined): string {
  if (!raw) {
    return '—';
  }
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) {
    return raw;
  }
  return d.toLocaleTimeString('zh-CN', { hour12: false });
}

/**
 * formatRelative 把 RFC3339 时间格式化为「多久之前」。
 *
 * now 允许注入，便于测试。
 */
export function formatRelative(raw: string | null | undefined, now = Date.now()): string {
  if (!raw) {
    return '—';
  }
  const t = new Date(raw).getTime();
  if (Number.isNaN(t)) {
    return '—';
  }
  const diff = Math.max(0, now - t);
  if (diff < 1000) {
    return '刚刚';
  }
  if (diff < 60_000) {
    return `${Math.floor(diff / 1000)} 秒前`;
  }
  if (diff < 3_600_000) {
    return `${Math.floor(diff / 60_000)} 分钟前`;
  }
  if (diff < 86_400_000) {
    return `${Math.floor(diff / 3_600_000)} 小时前`;
  }
  return `${Math.floor(diff / 86_400_000)} 天前`;
}

/** formatStatusCodes 把状态码分布格式化为 "201: 4786，403: 12"。 */
export function formatStatusCodes(codes: Record<string, number> | undefined): string {
  if (!codes) {
    return '—';
  }
  const entries = Object.entries(codes).sort((a, b) => b[1] - a[1]);
  if (entries.length === 0) {
    return '—';
  }
  return entries.map(([code, count]) => `${code}: ${formatNumber(count)}`).join('，');
}

/** truncate 截断长字符串（保留前缀），用于任务 ID / 连接串展示。 */
export function truncate(value: string, max = 12): string {
  if (value.length <= max) {
    return value;
  }
  return `${value.slice(0, max)}…`;
}

/** KIND_LABELS 是任务类型（场景 kind）的中文名。 */
export const KIND_LABELS: Record<string, string> = {
  generic_upload: '通用上传',
  generic_download: '通用下载',
  generic_mixed: '通用混合',
  http_probe: 'HTTP 拨测',
  baseline: '基线测试',
  maven: 'Maven 压测',
  npm: 'Npm 压测',
  pip: 'Python 压测',
  docker: 'Docker 压测',
};

/** taskKindLabel 返回任务类型的中文名（未知类型回落到原值）。 */
export function taskKindLabel(kind: string): string {
  return KIND_LABELS[kind] ?? kind;
}
