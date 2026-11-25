package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestSessions 创建一个测试用会话管理器。
func newTestSessions(t *testing.T, ttl time.Duration) *SessionManager {
	t.Helper()
	return NewSessionManager([]byte("test-secret-key-0123456789"), ttl)
}

// TestSessionIssueAndValidate 验证：签发的会话 Cookie 可通过校验。
func TestSessionIssueAndValidate(t *testing.T) {
	m := newTestSessions(t, time.Hour)
	rec := httptest.NewRecorder()
	m.Issue(rec)

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("Cookie 数量 = %d, 期望 1", len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != SessionCookieName {
		t.Errorf("Cookie 名 = %q, 期望 %q", cookie.Name, SessionCookieName)
	}
	if !cookie.HttpOnly {
		t.Error("会话 Cookie 应为 HttpOnly")
	}
	if cookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("SameSite = %v, 期望 Strict", cookie.SameSite)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/slaves", nil)
	req.AddCookie(cookie)
	if !m.Validate(req) {
		t.Error("刚签发的会话应校验通过")
	}
}

// TestSessionRejectsTamperedCookie 验证：签名被篡改的 Cookie 校验失败。
func TestSessionRejectsTamperedCookie(t *testing.T) {
	m := newTestSessions(t, time.Hour)
	rec := httptest.NewRecorder()
	m.Issue(rec)
	cookie := rec.Result().Cookies()[0]

	parts := strings.SplitN(cookie.Value, ".", 2)
	if len(parts) != 2 {
		t.Fatalf("会话格式异常: %q", cookie.Value)
	}
	tampered := parts[0] + "." + flipLast(parts[1])

	req := httptest.NewRequest(http.MethodGet, "/api/v1/slaves", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tampered})
	if m.Validate(req) {
		t.Error("签名被篡改的会话应校验失败")
	}
	if m.Verify(tampered) {
		t.Error("签名被篡改的令牌应校验失败")
	}
}

// TestSessionRejectsExpired 验证：过期会话校验失败。
func TestSessionRejectsExpired(t *testing.T) {
	m := newTestSessions(t, time.Hour)
	expired := m.sign(time.Now().Add(-time.Minute))

	if m.Verify(expired) {
		t.Error("过期会话应校验失败")
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/slaves", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: expired})
	if m.Validate(req) {
		t.Error("过期会话应校验失败")
	}
}

// TestSessionRejectsGarbage 验证：非法令牌校验失败且不 panic。
func TestSessionRejectsGarbage(t *testing.T) {
	m := newTestSessions(t, time.Hour)
	for _, token := range []string{"", "abc", "a.b", "....", "YWJj.deadbeef"} {
		if m.Verify(token) {
			t.Errorf("非法令牌 %q 应校验失败", token)
		}
	}
}

// TestRequireAuthMiddleware 验证：无 Cookie / 非法 Cookie 一律 401。
func TestRequireAuthMiddleware(t *testing.T) {
	m := newTestSessions(t, time.Hour)
	handler := NewHandler(m).RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/slaves", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 Cookie 访问状态码 = %d, 期望 401", rec.Code)
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/slaves", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "bogus.token"})
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("非法 Cookie 访问状态码 = %d, 期望 401", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/slaves", nil)
	rec2 := httptest.NewRecorder()
	m.Issue(rec2)
	req.AddCookie(rec2.Result().Cookies()[0])
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("有效会话访问状态码 = %d, 期望 200", rec.Code)
	}
}

// TestSPAFallback 验证：未知路径回退到 index.html 且 Content-Type 为 text/html。
func TestSPAFallback(t *testing.T) {
	m := newTestSessions(t, time.Hour)
	handler := NewHandler(m)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/reports/some-id", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("SPA 兜底状态码 = %d, 期望 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, 期望 text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), "<div id=\"root\">") {
		t.Errorf("SPA 兜底内容不是 index.html: %q", rec.Body.String()[:min(80, len(rec.Body.String()))])
	}
}

// TestStaticAssets 验证：app.js / app.css 可访问且带正确的 Content-Type。
func TestStaticAssets(t *testing.T) {
	m := newTestSessions(t, time.Hour)
	handler := NewHandler(m)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("app.js 状态码 = %d, 期望 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("app.js Content-Type = %q", ct)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("app.css 状态码 = %d, 期望 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/css") {
		t.Errorf("app.css Content-Type = %q", ct)
	}
}

// flipLast 翻转字符串的最后一个字符（用于构造被篡改的签名）。
func flipLast(s string) string {
	if s == "" {
		return "0"
	}
	last := s[len(s)-1]
	replacement := byte('a')
	if last == 'a' {
		replacement = 'b'
	}
	return s[:len(s)-1] + string(replacement)
}

// min 返回两数中的较小者。
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
