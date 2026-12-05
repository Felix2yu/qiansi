// Package web 提供前端产物托管：磁盘目录优先，否则 go:embed 内嵌产物。
// 与 feixi/guanfu/huozhi 范式一致，使发布产物为自包含单文件。
package web

import (
	"embed"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
)

// Go 内置的扩展名表里没有 .webmanifest，TypeByExtension 返回空串后
// ServeContent 会按内容嗅探成 text/plain，而 Safari 只接受 application/manifest+json。
func init() {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// 构建时由 frontend-stage-command 把 web/dist 拷到本目录再编译。
// 未构建时目录里只有 .gitkeep，HasBuild 返回 false。
//
// 必须用 all:：Vite 产物含 _app/ 等下划线目录，go:embed 默认排除 _ 开头条目。
//
//go:embed all:dist
var embedded embed.FS

// HasBuild 判断是否内嵌了真实前端产物。
func HasBuild() bool {
	b, err := embedded.ReadFile("dist/index.html")
	return err == nil && len(b) > 0
}

// FS 返回内嵌产物（根为 dist 内容）。调用方需先确认 HasBuild。
func FS() fs.FS {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return embedded
	}
	return sub
}

// HasBuildDir 判断磁盘目录是否含真实产物（供选择挂载源）。
func HasBuildDir(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "index.html"))
	return err == nil && !st.IsDir()
}
