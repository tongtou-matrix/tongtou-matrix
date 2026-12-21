package web

import "embed"

// Assets contains only local, immutable workbench resources.
//
//go:embed index.html app.css auth.js api.js app.js process_bar.js autonomous.js workbench.js pane_helpers.js pane_card.js pane_metrics.js pane_activity.js stream_runner.js welcome.js lifecycle.js lineup.js evidence.js pr_reply.js history.js connect.js markdown.js drawers.js worktrees.js palette.js brief_bridge.js logo.jpg hero.jpg hero-light.jpg hero-morandi.jpg
var Assets embed.FS
