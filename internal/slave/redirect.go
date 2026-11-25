package slave

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// redirectCtxKey 是把本请求的跳记录器放进 context 的键。
type redirectCtxKey struct{}

// redirectRecorder 记录**单次逻辑请求**的每一跳，通过 context 传递，避免多槽位串扰。
type redirectRecorder struct {
	mu   sync.Mutex
	hops []redirectHop
}

// redirectHop 是一次 HTTP 往返的记录。
type redirectHop struct {
	status   int
	dur      time.Duration
	location string
}

// newRedirectRecorder 创建空的跳记录器。
func newRedirectRecorder() *redirectRecorder {
	return &redirectRecorder{}
}

// record 追加一跳。
func (r *redirectRecorder) record(h redirectHop) {
	r.mu.Lock()
	r.hops = append(r.hops, h)
	r.mu.Unlock()
}

// hopsSnapshot 返回当前记录的快照。
func (r *redirectRecorder) hopsSnapshot() []redirectHop {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]redirectHop(nil), r.hops...)
}

// redirectTracer 包装 http.RoundTripper，在每一跳响应返回时把记录写入
// request context 里的 recorder（若存在）。
//
// 为什么不用 CheckRedirect 回调计时：
//   - CheckRedirect 在重定向**发出前**调用，拿不到该跳的响应耗时；
//   - httptrace.ClientTrace 文档明确说明没有跨越重定向链的钩子。
//
// 包装 RoundTripper 是唯一能逐跳计时、又不改变 Go 默认重定向语义
// （跨域剥离 Authorization、Location 解析、10 跳上限）的方式。
type redirectTracer struct {
	base http.RoundTripper
}

// newRedirectTracer 包装底层 transport。
func newRedirectTracer(base http.RoundTripper) *redirectTracer {
	return &redirectTracer{base: base}
}

// RoundTrip 实现 http.RoundTripper：记录本跳耗时后原样返回响应。
func (t *redirectTracer) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.base.RoundTrip(req)
	dur := time.Since(start)

	// 只记录带 recorder 的请求（压测请求），master 轮询等内部请求不记。
	if rec, ok := req.Context().Value(redirectCtxKey{}).(*redirectRecorder); ok && rec != nil {
		hop := redirectHop{status: 0, dur: dur}
		if resp != nil {
			hop.status = resp.StatusCode
			hop.location = resp.Header.Get("Location")
		}
		rec.record(hop)
	}
	return resp, err
}

// withRedirectRecorder 把 recorder 注入 context。
func withRedirectRecorder(ctx context.Context, rec *redirectRecorder) context.Context {
	return context.WithValue(ctx, redirectCtxKey{}, rec)
}

// isRedirectStatus 判断是否为需要跟随的重定向状态码。
func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently, // 301
		http.StatusFound,             // 302
		http.StatusSeeOther,          // 303
		http.StatusTemporaryRedirect, // 307
		http.StatusPermanentRedirect: // 308
		return true
	}
	return false
}

// redirectedHops 从跳序列中取出「产生了重定向的跳」（有 Location 的 3xx）。
func redirectedHops(hops []redirectHop) []redirectHop {
	out := make([]redirectHop, 0, len(hops))
	for _, h := range hops {
		if isRedirectStatus(h.status) && h.location != "" {
			out = append(out, h)
		}
	}
	return out
}
