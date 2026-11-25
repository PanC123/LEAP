package webui

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// writeAPIError 输出统一的 JSON 错误响应。
func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	body := map[string]any{
		"error": map[string]string{"code": code, "message": message},
	}
	_ = json.NewEncoder(w).Encode(body)
}

// Handler 提供静态资源路由 + SPA 兜底 + 鉴权中间件。
type Handler struct {
	sessions *SessionManager
	files    fs.FS
}

// NewHandler 创建静态资源处理器。
func NewHandler(sessions *SessionManager) *Handler {
	h := &Handler{sessions: sessions}
	if files, err := FS(); err == nil {
		h.files = files
	}
	return h
}

// ServeHTTP 处理静态资源；路径未命中实际文件时回退到 index.html。
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.files == nil {
		http.Error(w, "前端产物缺失", http.StatusInternalServerError)
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" || name == "." {
		name = "index.html"
	}
	if data, err := fs.ReadFile(h.files, name); err == nil {
		h.serveFile(w, r, name, data)
		return
	}
	// SPA 兜底：前端路由刷新时返回 index.html。
	data, err := fs.ReadFile(h.files, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h.serveFile(w, r, "index.html", data)
}

// serveFile 输出静态文件内容。
func (h *Handler) serveFile(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	switch {
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(name, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case strings.HasSuffix(name, ".ico"):
		w.Header().Set("Content-Type", "image/x-icon")
	case strings.HasSuffix(name, ".png"):
		w.Header().Set("Content-Type", "image/png")
	case strings.HasSuffix(name, ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml")
	case strings.HasSuffix(name, ".webp"):
		w.Header().Set("Content-Type", "image/webp")
	case strings.HasSuffix(name, ".woff2"):
		w.Header().Set("Content-Type", "font/woff2")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	// 产物文件名固定，缓存 1 分钟即可；开发期用 no-cache 便于即时生效。
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// RequireAuth 返回要求有效会话的中间件。
func (h *Handler) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.sessions == nil || !h.sessions.Validate(r) {
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "请先登录")
			return
		}
		next.ServeHTTP(w, r)
	})
}
