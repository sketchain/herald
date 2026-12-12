package mcp

import (
	"github.com/mark3labs/mcp-go/server"

	"github.com/sketchain/litmus/internal/registry"
)

// Deps holds shared dependencies injected into MCP handlers.
type Deps struct {
	Registry *registry.Service
	// MCPURL is the public URL of the /mcp endpoint, used in onboarding hints.
	MCPURL  string
	Version string
}

// serverInstructions are returned to the client during MCP initialize.
const serverInstructions = `Multi-agent work status registry / 多 agent 工作状态登记服务.

Three kinds of callers share this endpoint, told apart by the Bearer token / 三种身份共用本端点，按 Bearer token 区分:
- Main thread (OAuth, e.g. claude.ai or the Litmus-iOS app): full access; reviews every project and thread.
  主线程（OAuth 连入，如 claude.ai 或 Litmus-iOS App）：全部权限，统览所有项目和线程。
- Project token (pt_...): may only call open_thread to register a new thread in its project.
  项目 token（pt_...）：只能调 open_thread，在本项目下登记新线程。
- Thread token (tt_...): may only read and write its own thread.
  线程 token（tt_...）：只能读写自己这个线程。

Threads: keep your status current. Call set_current / set_status / add_todo / update_todo / remove_todo whenever you finish a task or your todo list changes.
线程：保持状态同步。每完成一项任务、或待办有变化时，调用 set_current / set_status / add_todo / update_todo / remove_todo 同步。

Changes made by the user on iOS are flagged "✏️ edited by the user on iOS": the user changed it by hand, so treat it as their decision.
用户在 iOS 上的修改会标注「✏️ 用户在 iOS 上手动修改过」：这是用户本人改的，请以此为准。`

// NewServer creates and configures the MCP server with all tools registered.
// The tool list each caller sees is filtered by its identity.
func NewServer(deps *Deps) *server.MCPServer {
	s := server.NewMCPServer(
		"Litmus",
		deps.Version,
		server.WithToolCapabilities(true),
		server.WithLogging(),
		server.WithInstructions(serverInstructions),
		server.WithToolFilter(filterTools),
	)

	registerTools(s, deps)

	return s
}
