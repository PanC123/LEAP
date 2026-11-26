package scenario

import (
	"fmt"
	"net/http"
	"strings"
)

// MavenRequest 是录制文件中一条可回放的 Maven 下载请求。
type MavenRequest struct {
	Method  string
	URL     string
	Headers map[string]string
}

// MavenPlan 是 Maven 回放场景：每个并发槽位按顺序循环执行全部请求。
type MavenPlan struct {
	Requests []MavenRequest
}

// buildMaven 构造 Maven 回放计划。
func buildMaven(spec Spec) (Plan, error) {
	if len(spec.MavenRequests) == 0 {
		return Plan{}, fmt.Errorf("%w: 制品请求列表不能为空", ErrInvalidSpec)
	}
	reqs := make([]MavenRequest, 0, len(spec.MavenRequests))
	for i, r := range spec.MavenRequests {
		method := strings.ToUpper(strings.TrimSpace(r.Method))
		if method == "" {
			method = http.MethodGet
		}
		if method != http.MethodGet && method != http.MethodHead {
			return Plan{}, fmt.Errorf("%w: 第 %d 条请求方法 %q 不支持（只支持 GET/HEAD）", ErrInvalidSpec, i+1, method)
		}
		if !strings.HasPrefix(r.URL, "http://") && !strings.HasPrefix(r.URL, "https://") {
			return Plan{}, fmt.Errorf("%w: 第 %d 条请求 URL 非法", ErrInvalidSpec, i+1)
		}
		headers := make(map[string]string, len(r.Headers))
		for k, v := range r.Headers {
			if strings.EqualFold(k, "host") || strings.EqualFold(k, "content-length") {
				continue
			}
			headers[k] = v
		}
		reqs = append(reqs, MavenRequest{Method: method, URL: r.URL, Headers: headers})
	}
	kind := spec.Kind
	if kind == "" {
		kind = KindMaven
	}
	return Plan{Kind: kind, Maven: &MavenPlan{Requests: reqs}}, nil
}
