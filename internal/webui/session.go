package webui

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SessionCookieName 是会话 Cookie 名称。
const SessionCookieName = "afb_session"

// 错误哨兵。
var (
	// ErrInvalidSession 表示会话无效或已过期。
	ErrInvalidSession = errors.New("会话无效或已过期")
)

// SessionManager 管理签名 Cookie 会话。
//
// Cookie 格式：afb_session=<payload>.<hmac>
//   - payload：base64url 编码的过期时间戳（Unix 秒）
//   - hmac：HMAC-SHA256(secret, payload) 的十六进制串
type SessionManager struct {
	secret []byte
	ttl    time.Duration
}

// NewSessionManager 创建会话管理器。
func NewSessionManager(secret []byte, ttl time.Duration) *SessionManager {
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	return &SessionManager{secret: secret, ttl: ttl}
}

// TTL 返回会话有效期。
func (m *SessionManager) TTL() time.Duration { return m.ttl }

// Issue 生成并写入会话 Cookie。
func (m *SessionManager) Issue(w http.ResponseWriter) {
	token := m.sign(time.Now().Add(m.ttl))
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(m.ttl.Seconds()),
	})
}

// Clear 清除会话 Cookie。
func (m *SessionManager) Clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

// Validate 校验请求中的会话 Cookie。
func (m *SessionManager) Validate(r *http.Request) bool {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil {
		return false
	}
	return m.Verify(cookie.Value)
}

// Verify 校验会话令牌。
func (m *SessionManager) Verify(token string) bool {
	_, err := m.parse(token)
	return err == nil
}

// sign 生成签名令牌。
func (m *SessionManager) sign(expireAt time.Time) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(expireAt.Unix(), 10)))
	return payload + "." + m.mac(payload)
}

// mac 计算载荷的 HMAC。
func (m *SessionManager) mac(payload string) string {
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// parse 解析并校验令牌，返回过期时间。
func (m *SessionManager) parse(token string) (time.Time, error) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return time.Time{}, ErrInvalidSession
	}
	expected := m.mac(parts[0])
	if !hmac.Equal([]byte(expected), []byte(parts[1])) {
		return time.Time{}, ErrInvalidSession
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return time.Time{}, ErrInvalidSession
	}
	expireUnix, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return time.Time{}, ErrInvalidSession
	}
	expireAt := time.Unix(expireUnix, 0)
	if time.Now().After(expireAt) {
		return time.Time{}, ErrInvalidSession
	}
	return expireAt, nil
}
