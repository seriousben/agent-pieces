// Package assets ships the vendored static widget surface: the shell page
// that acts as the MCP Apps host, the bridge JS speaking the MCP Apps
// subset (ui/initialize, tool-input, tool-result, tools/call, ping) over
// JSON-RPC 2.0 postMessage, and the schema-form kit that renders specs and
// posts submits.
//
// Everything here is served with CSP "script-src 'self'": no inline
// script, no eval. The kit renders text via textContent only.
package assets

import "embed"

// Files are the static assets, embedded at build time.
//
//go:embed shell.html shell.js bridge.js kit.js kit.css
var Files embed.FS
