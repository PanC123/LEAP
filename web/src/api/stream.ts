/**
 * SSE 订阅封装：EventSource + 自动重连 + 连接状态可观测。
 *
 * 后端每 1s 推一帧 metrics，另外在 slave 状态变化与任务状态变化时推 slaves / task 事件。
 */

/** STREAM_URL 是 SSE 端点。 */
const STREAM_URL = '/api/v1/stream';

/** StreamEventType 是服务端推送的事件类型。 */
export type StreamEventType = 'metrics' | 'slaves' | 'task';

/** StreamListener 是事件回调。 */
export type StreamListener = (type: StreamEventType, data: unknown) => void;

/** ConnectionState 是 SSE 连接状态。 */
export type ConnectionState = 'connecting' | 'open' | 'closed';

/** StreamOptions 是订阅选项。 */
export interface StreamOptions {
  /** 事件回调。 */
  onEvent: StreamListener;
  /** 连接状态变化回调（用于侧边栏的连接指示灯）。 */
  onState?: (state: ConnectionState) => void;
}

/**
 * subscribe 订阅服务端事件流，返回取消订阅函数。
 *
 * EventSource 自带断线重连；这里额外暴露连接状态，
 * 让 UI 能区分「正在重连」与「已断开」，而不是静默地不更新。
 */
export function subscribe(options: StreamOptions): () => void {
  const source = new EventSource(STREAM_URL, { withCredentials: true });

  const handle = (type: StreamEventType) => (ev: MessageEvent) => {
    let payload: unknown = null;
    try {
      payload = JSON.parse(ev.data);
    } catch {
      payload = ev.data;
    }
    options.onEvent(type, payload);
  };

  source.addEventListener('metrics', handle('metrics') as EventListener);
  source.addEventListener('slaves', handle('slaves') as EventListener);
  source.addEventListener('task', handle('task') as EventListener);

  source.onopen = () => options.onState?.('open');
  source.onerror = () => {
    // EventSource 会自行重连（readyState === CONNECTING），此时标记为 connecting。
    options.onState?.(source.readyState === EventSource.CLOSED ? 'closed' : 'connecting');
  };

  return () => {
    source.close();
    options.onState?.('closed');
  };
}
