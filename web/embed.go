// Package web 嵌入 Vue 前端构建产物（web/dist）。
// 构建顺序：先在 web/ 下 npm run build 生成 dist，再 go build。
// 仓库中保留了 dist/index.html 占位页，保证未构建前端时 go build 也能通过。
package web

import "embed"

// Dist 是前端静态文件系统，根目录下含 dist/ 子目录。
//
//go:embed all:dist
var Dist embed.FS
