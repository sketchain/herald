package mcp

import (
	"github.com/mark3labs/mcp-go/server"
)

// registerTools registers the MCP tools exposed on /mcp.
// The remote-execution tool set has been removed; no tools are registered yet.
func registerTools(_ *server.MCPServer, _ *Deps) {}
