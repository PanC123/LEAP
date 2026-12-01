/**
 * REST 客户端：统一错误处理、401 跳登录。
 *
 * 所有后端暴露的浏览器侧端点都在这里封装，页面不直接调 fetch。
 */

/** BASE 是 API 前缀。 */
const BASE = '/api/v1';

/** ApiError 是后端返回的统一错误。 */
export class ApiError extends Error {
  constructor(
    public readonly status: number,
    public readonly code: string,
    message: string,
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

/** SlaveRole 是 slave 的角色。 */
export type SlaveRole = 'worker' | 'monitor';

/** CleanupResult 是 slave 最近一次本地文件清理结果。 */
export interface CleanupResult {
  cleanup_id: string;
  before_unix: number;
  files_removed: number;
  bytes_freed: number;
  at: string;
  error?: string;
}

/** CleanupNodeResult 是清理接口返回的单个节点执行结果。 */
export interface CleanupNodeResult {
  slave_id: string;
  hostname: string;
  files_removed: number;
  bytes_freed: number;
  error?: string;
  at: string;
}

/** CleanupFilesResult 是清理 slave 本地文件的接口响应。 */
export interface CleanupFilesResult {
  sent: number;
  skipped: number;
  pending: number;
  before: string;
  results: CleanupNodeResult[];
}

/** Slave 是 slave 列表项与 SSE 快照中的 slave 运行时状态。 */
export interface Slave {
  id: string;
  label: string;
  hostname: string;
  /** 用户自定义名称（图表图例显示用）；为空时回落主机名。 */
  name?: string;
  /** slave 二进制版本。 */
  agent_version?: string;
  /** 角色：worker=执行压测，monitor=只采集 OS 指标、不参与压测。 */
  role: SlaveRole;
  state: 'pending' | 'trusted' | 'revoked';
  online: boolean;
  last_seen: string;
  first_seen: string;
  weight: number;
  /** 带宽上限覆盖（bit/s）；0 = 继承全局缺省标称带宽。 */
  bandwidth_limit_bps: number;
  /** 磁盘水位（默认 0.90）。 */
  disk_watermark: number;
  quota: number;
  target: number;
  actual: number;
  local_cap: number;
  limit_reason: string;
  cmd_version: number;
  cmd_ack: number;
  os: {
    cpu_percent: number;
    mem_total_bytes: number;
    mem_used_bytes: number;
    disk_read_bps: number;
    disk_write_bps: number;
    net_rx_bps: number;
    net_tx_bps: number;
    // CPU 细分（百分比）。
    cpu_user_percent?: number;
    cpu_nice_percent?: number;
    cpu_system_percent?: number;
    cpu_iowait_percent?: number;
    cpu_idle_percent?: number;
    cpu_softirq_percent?: number;
    // 内存细分（字节）。
    mem_cache_bytes?: number;
    mem_buffer_bytes?: number;
    mem_anon_bytes?: number;
    mem_slab_bytes?: number;
    mem_shared_bytes?: number;
    mem_swap_total_bytes?: number;
    mem_swap_used_bytes?: number;
    // 磁盘 IO 利用率与延迟。
    disk_io_util_percent?: number;
    disk_io_ms?: number;
    disk_await_ms?: number;
    disk_read_ops?: number;
    disk_write_ops?: number;
    disk_read_iops?: number;
    disk_write_iops?: number;
    // 网卡按接口的流向（bit/s）。
    net_rx_bps_by_iface?: Record<string, number>;
    net_tx_bps_by_iface?: Record<string, number>;
    // 网卡利用率（%），以及链路速率（bit/s）。
    net_util_percent?: number;
    net_speed_bps?: number;
    net_util_percent_by_iface?: Record<string, number>;
    net_speed_bps_by_iface?: Record<string, number>;
  };
  load: {
    attempts_total: number;
    attempts_failed: number;
    completed_ok: number;
    completed_aborted: number;
    bytes_uploaded: number;
    bytes_downloaded: number;
    concurrency_actual: number;
    concurrency_target: number;
  };
  bandwidth: {
    upload_bps: number;
    download_bps: number;
    nic_rx_bps: number;
    nic_tx_bps: number;
  };
  latency: {
    count: number;
    p50_ms: number;
    p95_ms: number;
    p99_ms: number;
    p999_ms: number;
    max_ms: number;
  };
  /** 最近一次本地文件清理结果（worker 上报）。 */
  cleanup?: CleanupResult;
}

/** CredentialView 是凭据的展示形态（只含掩码）。 */
export interface CredentialView {
  id: string;
  name: string;
  kind: string;
  username: string;
  masked: string;
}

/** Target 是目标节点配置。 */
export interface Target {
  id: string;
  name: string;
  base_url: string;
  repo_path: string;
  credential_id: string;
  created_at: string;
  updated_at: string;
}

/** TaskRow 是任务列表项。 */
export interface TaskRow {
  id: string;
  name: string;
  kind: string;
  status: string;
  target_id: string;
  target_concurrency: number;
  ramp_seconds: number;
  file_size: number;
  file_count: number;
  upload_percent: number;
  baseline_iterations: number;
  error: string;
  created_at: string;
  started_at: string | null;
  ended_at: string | null;
}

/** TaskSummary 是任务汇总。 */
export interface TaskSummary {
  task_id: string;
  status: string;
  started_at: string | null;
  ended_at: string | null;
  created_at: string;
  duration_sec: number;
  target_concurrency: number;
  peak_concurrency: number;
  attempts_total: number;
  attempts_failed: number;
  completed_ok: number;
  completed_aborted: number;
  bytes_uploaded: number;
  bytes_downloaded: number;
  upload_bps: number;
  download_bps: number;
  total_bps: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
  p999_ms: number;
  max_ms: number;
  /** 重定向跳的独立分位快照；历史库（迁移前）可能没有此字段。 */
  redirect?: {
    count: number;
    p50_ms: number;
    p95_ms: number;
    p99_ms: number;
    p999_ms: number;
    max_ms: number;
  };
  status_codes: Record<string, number>;
  slaves_confirmed: number;
  slaves_timed_out: number;
}

/** TaskSummarySlave 是单 slave 的汇总。 */
export interface TaskSummarySlave {
  task_id: string;
  slave_id: string;
  confirmed: boolean;
  attempts_total: number;
  attempts_failed: number;
  completed_ok: number;
  completed_aborted: number;
  bytes_uploaded: number;
  bytes_downloaded: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
  status_codes: Record<string, number>;
}

/** TaskDetail 是任务详情。 */
export interface TaskDetail {
  task: TaskRow;
  summary?: TaskSummary;
  slaves?: TaskSummarySlave[];
  /** 运行中任务的实时计数（尚无汇总时由后端给出）。 */
  live?: MetricsSnapshot;
}

/** MetricsSnapshot 是 SSE 推送的指标快照。 */
export interface MetricsSnapshot {
  task_id: string;
  /** 当前任务的场景类型；浏览器晚于任务连上时用于跳转/展示。 */
  task_kind?: string;
  ts: string;
  target_concurrency: number;
  actual_concurrency: number;
  attempts_total: number;
  attempts_failed: number;
  completed_ok: number;
  completed_aborted: number;
  upload_bps: number;
  download_bps: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
  /** 按目标 host 的累计流量 Top（最多 20 条）。 */
  destinations?: DestinationStat[];
  /** monitor 节点按 TCP 连接方向聚合的流量 Top。 */
  monitor_flows?: SocketFlow[];
  slaves: Slave[];
}

/** SocketFlow 是 monitor 主机上一条连接方向流量。 */
export interface SocketFlow {
  direction: 'inbound' | 'outbound' | string;
  source: string;
  destination: string;
  bps: number;
  bytes: number;
}

/** DestinationStat 是按目标 host 聚合的累计流量。 */
export interface DestinationStat {
  host: string;
  ip?: string;
  requests: number;
  failed: number;
  tx_bytes: number;
  rx_bytes: number;
}

/** TaskEvent 是 SSE 推送的任务状态变化事件。 */
export interface TaskEvent {
  id: string;
  kind: string;
  status: string;
  target_concurrency: number;
  confirmed: number;
  timed_out: number;
  error: string;
}

/** GenericTaskRequest 是创建通用任务的请求体。 */
export interface GenericTaskRequest {
  name: string;
  kind: 'generic_upload' | 'generic_download' | 'generic_mixed';
  target_id?: string;
  base_url: string;
  repo_path: string;
  credential_id?: string;
  file_size: number;
  file_count: number;
  upload_percent: number;
  upload_mode?: 'dedup' | 'unique';
  unique_path?: boolean;
  target_concurrency: number;
  ramp_seconds: number;
}

/** ActiveTask 是运行中的任务（按场景类型过滤）。 */
export interface ActiveTask {
  id: string;
  name: string;
  kind: string;
  status: string;
  target_concurrency: number;
  confirmed: number;
  timed_out: number;
  created_at: string;
  started_at: string | null;
}

/** ProbeTaskRequest 是创建 HTTP 拨测任务的请求体。 */
export interface ProbeTaskRequest {
  name: string;
  /** 完整 URL（手写模式）。 */
  url: string;
  method: string;
  headers?: Record<string, string>;
  credential_id?: string;
  target_concurrency: number;
  ramp_seconds: number;
  /** 请求体内容。 */
  body?: string;
  /** 请求体类型：json|text|form|xml|html|raw。 */
  body_type?: string;
  /** 选了 Artifactory 目标时传它；此时 url 可留空，由后端拼「目标地址 + 上下文根」。 */
  target_id?: string;
  /** 上下文根（如 /artifactory/api/system/ping），配合 target_id 使用。 */
  context_path?: string;
}

/** TargetTestResult 是目标连通性测试的结果。 */
export interface TargetTestResult {
  ok: boolean;
  url: string;
  status?: number;
  elapsed_ms: number;
  body?: string;
  error?: string;
}

/** BaselineTargetInput 是基线场景的目标节点。 */
export interface BaselineTargetInput {
  name: string;
  url: string;
  repo?: string;
  /** 已保存目标的 ID；master 会据此解析 URL/仓库/凭据。 */
  target_id?: string;
  /** 该目标单独的凭据 ID；为空时回落到任务级凭据。 */
  credential_id?: string;
  /** 该目标专属的请求头（如各节点用不同账号时的 Authorization）。 */
  header?: Record<string, string>;
}

/** BaselineTaskRequest 是创建基线任务的请求体。 */
export interface BaselineTaskRequest {
  name: string;
  /** 任务级凭据（所有目标共用）；目标自带 header.authorization 时优先。 */
  credential_id?: string;
  targets: BaselineTargetInput[];
  iterations: number;
  file_size: number;
  ramp_seconds: number;
}

/** SampleRow 是历史回放的采样点。 */
export interface SampleRow {
  task_id: string;
  slave_id: string;
  ts: string;
  target_concurrency: number;
  actual_concurrency: number;
  attempts_total: number;
  attempts_failed: number;
  completed_ok: number;
  /** 上传速率（bit/s）。 */
  upload_bps: number;
  /** 下载速率（bit/s）。 */
  download_bps: number;
  cpu_percent: number;
  mem_used_bytes: number;
  /** 磁盘读速率（bit/s）。 */
  disk_read_bps: number;
  /** 磁盘写速率（bit/s）。 */
  disk_write_bps: number;
  /** 网卡总 RX / TX（bit/s）。 */
  nic_rx_bps: number;
  nic_tx_bps: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
  /** 全局分位（所有 worker 请求合并）；旧数据为 0。 */
  global_p50_ms?: number;
  global_p95_ms?: number;
  global_p99_ms?: number;
  limit_reason: string;
  /** OS 指标细分（CPU/内存分项、磁盘 IO、网卡按接口流向）；monitor 节点才有。 */
  os_detail?: Record<string, unknown>;
}

/**
 * listOf 把接口返回值规整为数组。
 *
 * 后端对空列表会返回 JSON `null`（Go 的 nil slice 序列化结果），
 * 前端一律按数组处理，避免 `null.length` 之类的运行时错误。
 */
function listOf<T>(value: T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : [];
}

/**
 * unauthorizedHandler 是会话失效时的处理回调。
 *
 * 由 App 注册（内部用路由跳转）。**不要用 `location.href` 整页跳转** ——
 * 那会丢弃 SPA 的全部状态并重新加载整个应用。
 */
let unauthorizedHandler: (() => void) | null = null;

/**
 * unauthorizedFired 记录「会话失效」是否已经触发过跳转。
 *
 * 页面常会并发发多个请求（SSE 之外还有 slaves / tasks / settings…）。
 * 会话过期时它们会**同时**收到 401，若每个都触发一次跳转，
 * 会造成重复导航、把用户从刚跳过去的页面又踢走。
 * 因此只让**第一个** 401 触发跳转；后续 401 直接抛错。
 *
 * 重新登录成功后（App 重新挂载）会重置该标记。
 */
let unauthorizedFired = false;

/**
 * resetUnauthorizedState 重置会话失效标记。
 *
 * 登录成功后调用，让后续的 401 能再次触发跳转。
 */
export function resetUnauthorizedState(): void {
  unauthorizedFired = false;
}

/**
 * setUnauthorizedHandler 注册会话失效的处理回调。
 *
 * 返回一个注销函数。App 卸载时应调用它，避免回调悬挂。
 */
export function setUnauthorizedHandler(fn: (() => void) | null): () => void {
  unauthorizedHandler = fn;
  return () => {
    if (unauthorizedHandler === fn) {
      unauthorizedHandler = null;
    }
  };
}

/**
 * handleUnauthorized 处理会话失效。
 *
 * 并发请求会同时收到 401，因此**只让第一个**触发跳转，
 * 否则重复导航会把用户从刚跳过去的页面又踢走。
 *
 * 已注册回调则交由它处理（路由级跳转）；
 * 没有回调（例如还在登录页、App 尚未挂载）就退回整页跳转，
 * 保证无论如何都不会把用户留在一个报 401 的页面上。
 */
function handleUnauthorized(): void {
  if (unauthorizedFired) {
    return;
  }
  unauthorizedFired = true;
  if (unauthorizedHandler) {
    unauthorizedHandler();
    return;
  }
  if (!location.pathname.startsWith('/login')) {
    location.href = '/login';
  }
}

/** request 发起一次 REST 请求。 */
async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(BASE + path, {
    method,
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: 'same-origin',
  });

  if (res.status === 401) {
    // 会话失效：交给上层做路由级跳转（不整页刷新，保留 SPA 状态）。
    handleUnauthorized();
    throw new ApiError(401, 'unauthorized', '未登录');
  }
  if (!res.ok) {
    let code = 'error';
    let message = `HTTP ${res.status}`;
    try {
      const parsed = (await res.json()) as { error?: { code?: string; message?: string } };
      code = parsed.error?.code ?? code;
      message = parsed.error?.message ?? message;
    } catch {
      // 响应体不是 JSON，保留默认信息。
    }
    throw new ApiError(res.status, code, message);
  }
  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}

/** MavenRecording 是一次 Maven 依赖录制的元数据。 */
export interface MavenRecording {
  id: string;
  name: string;
  domain: string;
  source: string;
  status: 'recording' | 'ready' | 'failed';
  request_count: number;
  error: string;
  created_at: string;
  updated_at: string;
}

/** ArtifactTool 是通用制品录制的工具类型。 */
export type ArtifactTool = 'npm' | 'pip' | 'docker';

/** ArtifactRecording 是一次 Npm/Python/Docker 依赖录制的元数据。 */
export interface ArtifactRecording {
  id: string;
  tool: ArtifactTool;
  name: string;
  domain: string;
  source: string;
  status: 'recording' | 'ready' | 'failed';
  request_count: number;
  error: string;
  created_at: string;
  updated_at: string;
}

/** MavenSettingsInfo 是上传的 settings.xml 元数据。 */
export interface MavenSettingsInfo {
  configured: boolean;
  size?: number;
  updated_at?: string;
}

/**
 * requestRaw 发送非 JSON 请求体（例如上传 settings.xml）。
 * 仅用于少量内部端点，错误处理与 request 保持一致。
 */
async function requestRaw<T>(method: string, path: string, body: string, contentType: string): Promise<T> {
  const res = await fetch(BASE + path, {
    method,
    headers: { 'Content-Type': contentType },
    body,
    credentials: 'same-origin',
  });
  if (res.status === 401) {
    handleUnauthorized();
    throw new ApiError(401, 'unauthorized', '未登录');
  }
  if (!res.ok) {
    let code = 'error';
    let message = `HTTP ${res.status}`;
    try {
      const parsed = (await res.json()) as { error?: { code?: string; message?: string } };
      code = parsed.error?.code ?? code;
      message = parsed.error?.message ?? message;
    } catch {
      // 保留默认错误。
    }
    throw new ApiError(res.status, code, message);
  }
  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}

/** api 是全部 REST 端点的封装。 */
export const api = {
  login: async (password: string) => {
    const res = await request<{ ok: boolean }>('POST', '/auth/login', { password });
    // 登录成功 → 重置「会话已失效」标记，后续 401 能再次触发跳转。
    unauthorizedFired = false;
    return res;
  },
  session: () => request<{ authenticated: boolean }>('GET', '/auth/session'),
  logout: () => request<void>('POST', '/auth/logout'),
  version: () => request<{ version: string }>('GET', '/version'),

  slaves: async () => listOf(await request<Slave[] | null>('GET', '/slaves')),
  trust: (id: string) => request<void>('POST', `/slaves/${id}/trust`),
  revoke: (id: string) => request<void>('DELETE', `/slaves/${id}`),
  /** 彻底删除一个已吊销的 slave（从列表/注册表移除）。 */
  purgeSlave: (id: string) => request<void>('DELETE', `/slaves/${id}/purge`),
  setWeight: (id: string, weight: number) => request<void>('POST', `/slaves/${id}/weight`, { weight }),
  setSlaveName: (id: string, name: string) => request<void>('POST', `/slaves/${id}/name`, { name }),
  setSlaveSettings: (id: string, bandwidthLimitBps: number, diskWatermark: number) =>
    request<void>('POST', `/slaves/${id}/settings`, {
      bandwidth_limit_bps: bandwidthLimitBps,
      disk_watermark: diskWatermark,
    }),
  evenWeights: (slaveIds?: string[]) =>
    request<void>('POST', '/slaves/weights/even', { slave_ids: slaveIds ?? [] }),

  credentials: async () => listOf(await request<CredentialView[] | null>('GET', '/credentials')),
  saveCredential: (c: { name: string; kind: string; username: string; secret: string }) =>
    request<CredentialView>('POST', '/credentials', c),
  deleteCredential: (id: string) => request<void>('DELETE', `/credentials/${id}`),

  targets: async () => listOf(await request<Target[] | null>('GET', '/targets')),
  saveTarget: (t: { name: string; base_url: string; repo_path: string; credential_id?: string }) =>
    request<Target>('POST', '/targets', t),
  deleteTarget: (id: string) => request<void>('DELETE', `/targets/${id}`),

  createGenericTask: (req: GenericTaskRequest) =>
    request<{ id: string; status: string }>('POST', '/tasks/generic', req),
  createProbeTask: (req: ProbeTaskRequest) =>
    request<{ id: string; status: string }>('POST', '/tasks/probe', req),
  /** activeTasks 返回指定场景类型下运行中的任务（用于「运行中任务」面板按类型隔离）。 */
  /** deleteTask 删除任务（历史报告）及其关联数据。 */
  deleteTask: (id: string) => request<void>('DELETE', `/tasks/${id}`),
  /** cleanupData 按保留天数清理历史数据。 */
  cleanupData: (keepDays: number, includeSamples: boolean) =>
    request<{ deleted_tasks: number; deleted_samples: number }>('POST', '/settings/cleanup', {
      keep_days: keepDays,
      include_samples: includeSamples,
    }),
  /** cleanupSlaveFiles 清理 worker 本地早于保留天数的压测文件。 */
  cleanupSlaveFiles: (keepDays: number) =>
    request<CleanupFilesResult>('POST', '/settings/cleanup-files', { keep_days: keepDays }),
  /** testTarget 测试 Artifactory 目标的连通性（探测 /api/system/ping）。 */
  testTarget: (req: { base_url: string; context_path?: string; credential_id?: string; target_id?: string }) =>
    request<TargetTestResult>('POST', '/targets/test', req),
  activeTasks: async (kind?: string) =>
    listOf(
      await request<ActiveTask[] | null>(
        'GET',
        kind ? `/tasks/active?kind=${encodeURIComponent(kind)}` : '/tasks/active',
      ),
    ),
  createBaselineTask: (req: BaselineTaskRequest) =>
    request<{ id: string; status: string }>('POST', '/tasks/baseline', req),

  setConcurrency: (id: string, target: number, rampSeconds: number) =>
    request<void>('POST', `/tasks/${id}/concurrency`, {
      target_concurrency: target,
      ramp_seconds: rampSeconds,
    }),
  stopTask: (id: string) => request<void>('POST', `/tasks/${id}/stop`),
  abortTask: (id: string) => request<void>('POST', `/tasks/${id}/abort`),

  tasks: async (status?: string) =>
    listOf(
      await request<TaskRow[] | null>(
        'GET',
        status ? `/tasks?status=${encodeURIComponent(status)}` : '/tasks',
      ),
    ),
  task: (id: string) => request<TaskDetail>('GET', `/tasks/${id}`),
  samples: async (id: string, opts?: { since?: string; limit?: number; slaveId?: string }) => {
    const q = new URLSearchParams();
    if (opts?.since) {
      q.set('since', opts.since);
    }
    if (opts?.limit) {
      q.set('limit', String(opts.limit));
    }
    if (opts?.slaveId) {
      q.set('slave_id', opts.slaveId);
    }
    const suffix = q.toString() ? `?${q.toString()}` : '';
    return listOf(await request<SampleRow[] | null>('GET', `/tasks/${id}/samples${suffix}`));
  },

  settings: () => request<Record<string, string>>('GET', '/settings'),
  putSettings: (settings: Record<string, string>) =>
    request<void>('PUT', '/settings', { settings: settings }),
  runScript: (body: { target: 'master' | 'all' | 'slave'; slave_id?: string; script: string }) =>
    request<{ sent: number; skipped: number; total?: number }>('POST', '/scripts', body),

  mavenSettings: () => request<MavenSettingsInfo>('GET', '/maven/settings'),
  saveMavenSettings: (xml: string) =>
    requestRaw<void>('POST', '/maven/settings', xml, 'application/xml'),

  mavenRecordings: async () =>
    listOf(await request<MavenRecording[] | null>('GET', '/maven/recordings')),
  mavenRecording: (id: string) => request<MavenRecording>('GET', `/maven/recordings/${id}`),
  createMavenRecording: (body: {
    name: string;
    domain: string;
    pom?: string;
    gavcs?: string;
    repo?: string;
    credential_id?: string;
  }) => request<{ id: string; status: string }>('POST', '/maven/recordings', body),
  importMavenRecording: (body: { name: string; domain: string; content: string }) =>
    request<{ id: string; status: string }>('POST', '/maven/recordings/import', body),
  deleteMavenRecording: (id: string) => request<void>('DELETE', `/maven/recordings/${id}`),
  startMavenTask: (body: {
    name: string;
    recording_id: string;
    target_concurrency: number;
    ramp_seconds: number;
    credential_id?: string;
  }) => request<{ id: string; status: string }>('POST', '/maven/tasks', body),

  artifactRecordings: async (tool: ArtifactTool) =>
    listOf(await request<ArtifactRecording[] | null>('GET', `/artifacts/${tool}/recordings`)),
  createArtifactRecording: (tool: ArtifactTool, body: {
    name: string;
    domain: string;
    source?: string;
    content: string;
    credential_id?: string;
  }) => request<{ id: string; status: string }>('POST', `/artifacts/${tool}/recordings`, body),
  importArtifactRecording: (tool: ArtifactTool, body: { name: string; domain: string; content: string }) =>
    request<{ id: string; status: string }>('POST', `/artifacts/${tool}/recordings/import`, body),
  deleteArtifactRecording: (tool: ArtifactTool, id: string) =>
    request<void>('DELETE', `/artifacts/${tool}/recordings/${id}`),
  startArtifactTask: (tool: ArtifactTool, body: {
    name: string;
    recording_id: string;
    target_concurrency: number;
    ramp_seconds: number;
    credential_id?: string;
  }) => request<{ id: string; status: string }>('POST', `/artifacts/${tool}/tasks`, body),
  changePassword: (oldPassword: string, newPassword: string) =>
    request<void>('POST', '/settings/password', {
      old_password: oldPassword,
      new_password: newPassword,
    }),

  bootstrap: () => request<{ bootstrap: string; revoked: boolean }>('GET', '/bootstrap'),
  rotateBootstrap: () => request<{ bootstrap: string }>('POST', '/bootstrap/rotate', {}),
};
