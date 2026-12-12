package mcp

import (
	"github.com/mark3labs/mcp-go/server"
)

// Deps holds shared dependencies injected into MCP handlers.
type Deps struct {
	Version string
}

// NewServer creates and configures the MCP server with all tools registered.
func NewServer(deps *Deps) *server.MCPServer {
	s := server.NewMCPServer(
		"Herald",
		deps.Version,
		server.WithToolCapabilities(true),
		server.WithLogging(),
	)

	registerTools(s, deps)

	return s
}
