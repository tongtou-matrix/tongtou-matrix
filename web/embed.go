package web

import "embed"

// Assets contains only local, immutable cockpit resources.
//
//go:embed index.html app.css app.js
var Assets embed.FS
