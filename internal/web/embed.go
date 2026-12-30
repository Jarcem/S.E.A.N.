package web

import "embed"

// Assets contains the dependency-free Web admin console.
//
//go:embed admin.html admin.css admin.js admin-monitor.js admin-config.js admin-console.css admin-config.css
var Assets embed.FS
