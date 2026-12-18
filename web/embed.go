package web

import "embed"

// Assets contains only local, immutable workbench resources.
//
//go:embed index.html logo.jpg css/*.css js/*.js js/views/*.js js/utils/*.js
var Assets embed.FS
