package web

import "embed"

// Assets contains only local, immutable workbench resources.
//
//go:embed index.html app.css api.js app.js workbench.js evidence.js history.js connect.js logo.jpg
var Assets embed.FS
