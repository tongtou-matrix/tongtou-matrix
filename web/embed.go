package web

import "embed"

// Assets contains only local, immutable workbench resources.
//
//go:embed index.html app.css api.js app.js workbench.js lifecycle.js lineup.js evidence.js history.js connect.js markdown.js drawers.js palette.js logo.jpg hero.jpg
var Assets embed.FS
