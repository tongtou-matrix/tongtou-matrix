package web

import "embed"

// Assets contains only local, immutable workbench resources.
//
//go:embed index.html app.css auth.js api.js app.js process_bar.js autonomous.js workbench.js pane_helpers.js pane_card.js pane_metrics.js pane_activity.js stream_runner.js welcome.js lifecycle.js lineup.js evidence.js pr_reply.js history.js connect.js markdown.js drawers.js worktrees.js palette.js brief_bridge.js logo.jpg hero.jpg hero-light.jpg hero-morandi.jpg
//go:embed seat_status.js thread_restore.js onboarding.js onboarding_steps.js seat_controls.js seat_scroll.js markdown_preview.js seat_queue.js seat_controls.css thread_tools.css onboarding.css seat_queue.css
var Assets embed.FS
