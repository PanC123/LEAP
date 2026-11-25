// Package webui 提供 master 内嵌的前端产物与会话管理。
package webui

import (
	"embed"
	"io/fs"
)

// distFS 是前端构建产物。
//
//go:embed all:dist
var distFS embed.FS

// FS 返回前端产物目录（根为 dist 的内容）。
func FS() (fs.FS, error) {
	return fs.Sub(distFS, "dist")
}
