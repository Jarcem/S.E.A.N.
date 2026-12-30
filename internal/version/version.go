// Package version holds the SEAN application version shown by the CLI, HTTP
// health/monitor endpoints, MCP server metadata and the update checker.
package version

// Version is the current SEAN application version. It intentionally stays in
// one place so the update checker and all exposed surfaces agree.
const Version = "1.3.1"
