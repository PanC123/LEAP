// Package slave 实现 slave 侧：连接 master、执行压测、采集与上报指标。
package slave

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const (
	// ConnectionScheme 是连接串的协议头：afb://<token>@<host>:<port>。
	ConnectionScheme = "afb"
	// DefaultMasterPort 是连接串未指定端口时的缺省端口。
	DefaultMasterPort = 8080
)

// 错误哨兵。
var (
	// ErrInvalidConnection 表示连接串格式非法。
	ErrInvalidConnection = errors.New("连接串格式非法")
)

// ConnectionSpec 是连接串解析结果。
type ConnectionSpec struct {
	Token string
	Host  string
	Port  int
}

// ParseConnection 解析 afb://<token>@<host>:<port>；缺省端口 8080。
func ParseConnection(raw string) (ConnectionSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ConnectionSpec{}, fmt.Errorf("%w: 连接串为空", ErrInvalidConnection)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ConnectionSpec{}, fmt.Errorf("%w: %v", ErrInvalidConnection, err)
	}
	if u.Scheme != ConnectionScheme {
		return ConnectionSpec{}, fmt.Errorf("%w: 协议头必须是 %s://", ErrInvalidConnection, ConnectionScheme)
	}
	token := ""
	if u.User != nil {
		token = u.User.Username()
	}
	if token == "" {
		return ConnectionSpec{}, fmt.Errorf("%w: 缺少引导码或 token", ErrInvalidConnection)
	}
	host := u.Hostname()
	if host == "" {
		return ConnectionSpec{}, fmt.Errorf("%w: 缺少 master 地址", ErrInvalidConnection)
	}
	port := DefaultMasterPort
	if raw := u.Port(); raw != "" {
		p, err := strconv.Atoi(raw)
		if err != nil || p <= 0 || p > 65535 {
			return ConnectionSpec{}, fmt.Errorf("%w: 端口非法: %q", ErrInvalidConnection, raw)
		}
		port = p
	}
	return ConnectionSpec{Token: token, Host: host, Port: port}, nil
}

// BaseURL 返回 master 的根 URL。
func (c ConnectionSpec) BaseURL() string {
	return fmt.Sprintf("http://%s:%d", c.Host, c.Port)
}

// String 返回连接串的可读形式（隐藏 token）。
func (c ConnectionSpec) String() string {
	return fmt.Sprintf("%s://***@%s:%d", ConnectionScheme, c.Host, c.Port)
}
