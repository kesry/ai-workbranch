// Package webui 内嵌控制台前端资源。
package webui

import "embed"

// FS 包含 index.html、app.js、style.css 与 base.js。
//
//go:embed index.html app.js style.css base.js
var FS embed.FS
