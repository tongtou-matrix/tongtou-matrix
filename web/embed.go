package web

import "embed"

// Assets contains only local, immutable workbench resources.
//
//go:embed index.html app.css app.js logo.jpg
var Assets embed.FS
