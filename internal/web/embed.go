package web

import "embed"

// Assets contains the dependency-free Web admin console.
//
//go:embed admin.html admin.css admin.js
var Assets embed.FS
