package mcp

import (
	"context"
	"log/slog"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/sketchain/litmus/internal/registry"
)

// toolRoles is the permission matrix: which identity kinds may call each tool.
// The registry service enforces the same rules; this table drives tool
// listing and gives a uniform error before any lookup happens.
var toolRoles = map[string][]registry.Kind{
	// Main thread only
	"create_project":       {registry.KindMain},
	"rotate_project_token": {registry.KindMain},
	"update_project_info":  {registry.KindMain},
	"project_overview":     {registry.KindMain},
	"list_threads":         {registry.KindMain},
	"get_thread":           {registry.KindMain},
	"rename_thread":        {registry.KindMain},
	"hide_thread":          {registry.KindMain},
	"unhide_thread":        {registry.KindMain},
	// Project token (main may also open threads, naming the project)
	"open_thread": {registry.KindMain, registry.KindProject},
	// Thread token only
	"get_my_thread": {registry.KindThread},
	"hide_self":     {registry.KindThread},
	// Thread-side writes: own thread, or any thread for main (with thread_id)
	"set_current": {registry.KindMain, registry.KindThread},
	"set_status":  {registry.KindMain, registry.KindThread},
	"add_todo":    {registry.KindMain, registry.KindThread},
	"update_todo": {registry.KindMain, registry.KindThread},
	"remove_todo": {registry.KindMain, registry.KindThread},
}

func allowed(tool string, k registry.Kind) bool {
	for _, r := range toolRoles[tool] {
		if r == k {
			return true
		}
	}
	return false
}

func filterTools(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
	who, ok := registry.IdentityFrom(ctx)
	if !ok {
		return nil
	}
	out := make([]mcp.Tool, 0, len(tools))
	for _, t := range tools {
		if allowed(t.Name, who.Kind) {
			out = append(out, t)
		}
	}
	return out
}

// toolFunc returns the text for Claude and the structuredContent for programs.
type toolFunc func(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error)

type handlers struct {
	reg    *registry.Service
	mcpURL string
}

// wrap authenticates, enforces the permission matrix, reclaims hidden threads
// and turns registry errors into explicit tool errors.
func (h *handlers) wrap(tool string, fn toolFunc) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		who, ok := registry.IdentityFrom(ctx)
		if !ok {
			return errorResult(registry.CodeForbidden, "未认证 / unauthenticated"), nil
		}
		if !allowed(tool, who.Kind) {
			slog.Warn("tool call denied", "tool", tool, "actor", who.Actor())
			return errorResult(registry.CodeForbidden, forbiddenMessage(tool, who.Kind)), nil
		}

		note := ""
		if tool != "hide_self" {
			reclaimed, err := h.reg.Reclaim(ctx, who)
			if err != nil {
				return h.fail(tool, who, err), nil
			}
			if reclaimed {
				note = "👋 线程已自动取消隐藏 / thread un-hidden automatically\n\n"
			}
		}

		text, structured, err := fn(ctx, who, req)
		if err != nil {
			return h.fail(tool, who, err), nil
		}
		slog.Info("tool call", "tool", tool, "actor", who.Actor())
		return mcp.NewToolResultStructured(structured, note+text), nil
	}
}

// codeInternal is reported for unexpected server failures (not a caller error).
const codeInternal registry.ErrorCode = "internal"

// errorResult builds a failed call: "❌ [code] message" for Claude and
// {code, message} as structuredContent, with isError set.
func errorResult(code registry.ErrorCode, message string) *mcp.CallToolResult {
	res := mcp.NewToolResultError("❌ [" + string(code) + "] " + message)
	res.StructuredContent = ErrorOut{Code: string(code), Message: message}
	return res
}

func (h *handlers) fail(tool string, who *registry.Identity, err error) *mcp.CallToolResult {
	if regErr, ok := errorsAsRegistry(err); ok {
		slog.Info("tool call rejected", "tool", tool, "actor", who.Actor(), "code", regErr.Code)
		return errorResult(regErr.Code, regErr.Message)
	}
	slog.Error("tool call failed", "tool", tool, "actor", who.Actor(), "error", err)
	return errorResult(codeInternal, "内部错误 / internal error")
}

func forbiddenMessage(tool string, k registry.Kind) string {
	switch k {
	case registry.KindProject:
		return "项目 token 只能调用 open_thread，不能调用 " + tool + " / a project token can only call open_thread, not " + tool
	case registry.KindThread:
		return "线程 token 只能读写自己的线程，不能调用 " + tool + " / a thread token can only read and write its own thread and cannot call " + tool
	default:
		return tool + " 仅限线程 token / " + tool + " requires a thread token"
	}
}

// Shared parameter descriptions.
const (
	descProject   = "Project ID or name / 项目 ID 或名称"
	descThreadID  = "Target thread ID. Required for the main thread; a thread token may omit it (defaults to its own thread) and cannot name another thread / 目标线程 ID。主线程必填；线程 token 可省略（默认自己），且不能指定其他线程"
	syncReminder  = " Call this whenever you finish a task or your todos change, to keep your status in sync / 完成任务或待办有变化时调用，保持状态同步。"
	descTodoState = "todo | doing | done"
)

func registerTools(s *server.MCPServer, deps *Deps) {
	h := &handlers{reg: deps.Registry, mcpURL: deps.MCPURL}

	// --- Main thread ---

	s.AddTool(mcp.NewTool("create_project",
		mcp.WithRawOutputSchema(outputSchema[ProjectTokenResult]()),
		mcp.WithDescription("Create a project / 新建项目. Main thread only. Call when a new piece of work needs its own group of agent threads. Returns the project token ONCE — hand it to the agents that should open threads in this project. / 仅主线程。需要为一项新工作建立线程分组时调用。项目 token 只返回这一次，交给需要在本项目下开线程的 agent。"),
		mcp.WithString("name", mcp.Required(), mcp.Description("Unique project name / 项目名（唯一）")),
		mcp.WithString("description", mcp.Description("Short description / 简短描述")),
	), h.wrap("create_project", h.createProject))

	s.AddTool(mcp.NewTool("rotate_project_token",
		mcp.WithRawOutputSchema(outputSchema[ProjectTokenResult]()),
		mcp.WithDescription("Rotate a project token / 轮换项目 token. Main thread only. Call when a project token leaked or should be revoked: a new token is returned once and the old one stops working immediately. Existing thread tokens are unaffected. / 仅主线程。项目 token 泄露或需作废时调用：返回新 token（仅此一次），旧 token 立即失效；已有线程 token 不受影响。"),
		mcp.WithString("project", mcp.Required(), mcp.Description(descProject)),
	), h.wrap("rotate_project_token", h.rotateProjectToken))

	s.AddTool(mcp.NewTool("update_project_info",
		mcp.WithRawOutputSchema(outputSchema[ProjectResult]()),
		mcp.WithDescription("Update project info / 更新项目信息. Main thread only. Call when the project's name, description, goal, direction or decisions change. Each field given replaces the stored value entirely; omitted fields are kept. The name must stay unique (conflict otherwise). / 仅主线程。项目名称、描述、目标、方向或决策变化时调用。传了的字段整体替换，没传的保持不变。名称必须唯一，重名返回 conflict。"),
		mcp.WithString("project", mcp.Required(), mcp.Description(descProject)),
		mcp.WithString("name", mcp.Description("New unique project name / 新项目名（唯一）")),
		mcp.WithString("description", mcp.Description("New short description (empty clears it) / 新的简短描述（传空则清空）")),
		mcp.WithString("goal", mcp.Description("Goal (markdown), replaces the whole field / 目标（markdown，整体替换）")),
		mcp.WithString("direction", mcp.Description("Direction (markdown), replaces the whole field / 方向（markdown，整体替换）")),
		mcp.WithString("decisions", mcp.Description("Decisions (markdown), replaces the whole field / 决策（markdown，整体替换）")),
	), h.wrap("update_project_info", h.updateProjectInfo))

	s.AddTool(mcp.NewTool("project_overview",
		mcp.WithRawOutputSchema(outputSchema[OverviewResult]()),
		mcp.WithDescription("Project overview / 项目总览. Main thread only. Call first to see the big picture. Without project: every project with thread counts (active/blocked/done), todo completion and last update. With project: its goal/direction/decisions plus one line per thread (hidden ones only with include_hidden). Shows who changed what last; changes the user made on iOS are flagged. / 仅主线程。统览全局时先调用。不传 project：列出所有项目的线程数、active/blocked/done 计数、待办完成比例、最近更新时间；传了：该项目的项目层内容 + 每个线程一行（已隐藏线程需 include_hidden）。会标出最近修改来源，用户在 iOS 上的手动修改会特别提示。"),
		mcp.WithString("project", mcp.Description(descProject+" (optional / 可选)")),
		mcp.WithBoolean("include_hidden", mcp.Description("With project: also list hidden threads (default false) / 传了 project 时：线程列表是否包含已隐藏线程（默认 false）")),
	), h.wrap("project_overview", h.projectOverview))

	s.AddTool(mcp.NewTool("list_threads",
		mcp.WithRawOutputSchema(outputSchema[ThreadsResult]()),
		mcp.WithDescription("List threads across projects / 跨项目平铺列出线程. Main thread only. Call to find threads by project or status, e.g. every blocked thread. Hidden threads are excluded unless include_hidden is true. / 仅主线程。按项目或状态查找线程时调用（例如所有 blocked 的线程）。默认不含已隐藏线程。"),
		mcp.WithString("project", mcp.Description(descProject+" (optional / 可选)")),
		mcp.WithString("status", mcp.Description("Filter by status / 按状态过滤"), mcp.Enum(registry.StatusActive, registry.StatusBlocked, registry.StatusDone)),
		mcp.WithBoolean("include_hidden", mcp.Description("Include hidden threads (default false) / 是否包含已隐藏线程（默认 false）")),
	), h.wrap("list_threads", h.listThreads))

	s.AddTool(mcp.NewTool("get_thread",
		mcp.WithRawOutputSchema(outputSchema[ThreadDetailResult]()),
		mcp.WithDescription("Thread details / 线程详情. Main thread only. Call to inspect one thread: its status, current activity, every todo, who changed it last and the 20 most recent change events. Changes the user made by hand on iOS are flagged (✏️). / 仅主线程。查看单个线程时调用：状态、当前在做什么、全部待办、最近修改来源、最近 20 条变更记录。用户在 iOS 上的手动修改会用 ✏️ 标出。"),
		mcp.WithString("thread_id", mcp.Required(), mcp.Description("Thread ID / 线程 ID")),
	), h.wrap("get_thread", h.getThread))

	s.AddTool(mcp.NewTool("rename_thread",
		mcp.WithRawOutputSchema(outputSchema[ThreadResult]()),
		mcp.WithDescription("Rename a thread / 重命名线程. Main thread only. Call when a thread's display name no longer fits its work. / 仅主线程。线程名不再贴切时调用。"),
		mcp.WithString("thread_id", mcp.Required(), mcp.Description("Thread ID / 线程 ID")),
		mcp.WithString("name", mcp.Required(), mcp.Description("New name / 新名称")),
	), h.wrap("rename_thread", h.renameThread))

	s.AddTool(mcp.NewTool("hide_thread",
		mcp.WithRawOutputSchema(outputSchema[ThreadResult]()),
		mcp.WithDescription("Hide a thread / 隐藏线程. Main thread only. Call to take a finished or abandoned thread out of overviews. It comes back automatically if its own token is used again, or via unhide_thread. / 仅主线程。把已结束或废弃的线程移出总览时调用。该线程原 token 再次使用时会自动取消隐藏，也可用 unhide_thread。"),
		mcp.WithString("thread_id", mcp.Required(), mcp.Description("Thread ID / 线程 ID")),
	), h.wrap("hide_thread", h.hideThread))

	s.AddTool(mcp.NewTool("unhide_thread",
		mcp.WithRawOutputSchema(outputSchema[ThreadResult]()),
		mcp.WithDescription("Unhide a thread / 取消隐藏线程. Main thread only. Call to bring a hidden thread back into overviews. / 仅主线程。让已隐藏线程重新出现在总览中时调用。"),
		mcp.WithString("thread_id", mcp.Required(), mcp.Description("Thread ID / 线程 ID")),
	), h.wrap("unhide_thread", h.unhideThread))

	// --- Project token ---

	s.AddTool(mcp.NewTool("open_thread",
		mcp.WithRawOutputSchema(outputSchema[OpenThreadResult]()),
		mcp.WithDescription("Open (register) a new thread / 登记新线程. Call once with the project token when an agent starts working in the project. Returns thread_id and the thread token ONCE: reconnect with the thread token and use it for every later call. The main thread may also call this, naming the project. / 用项目 token 在 agent 开始参与项目时调用一次。返回 thread_id 和线程 token（仅此一次）：之后改用线程 token 连接并调用。主线程也可调用，需指定 project。"),
		mcp.WithString("name", mcp.Description("Thread name; auto-generated as <project>-<random> if omitted / 线程名，不传则自动生成为「项目名-短随机串」")),
		mcp.WithString("project", mcp.Description(descProject+". Required for the main thread; a project token always opens in its own project / 主线程必填；项目 token 固定为自己的项目")),
	), h.wrap("open_thread", h.openThread))

	// --- Thread token ---

	s.AddTool(mcp.NewTool("get_my_thread",
		mcp.WithRawOutputSchema(outputSchema[ThreadDetailResult]()),
		mcp.WithDescription("Read my thread / 读取自己的线程. Thread token only. Call at the start of a session or after a context reset to recover your current activity, status and todos. If the user edited your thread by hand on iOS, the result says so (✏️) — take their changes into account. / 仅线程 token。会话开始或上下文重置后调用，找回自己的当前状态和待办。如果用户在 iOS 上手动改过你的线程，结果里会用 ✏️ 提示，请以用户的修改为准。"),
	), h.wrap("get_my_thread", h.getMyThread))

	s.AddTool(mcp.NewTool("set_current",
		mcp.WithRawOutputSchema(outputSchema[ThreadResult]()),
		mcp.WithDescription("Set what I'm doing now / 设置当前在做什么. One sentence, replaces the previous value."+syncReminder+" / 一句话，整体替换。"),
		mcp.WithString("text", mcp.Required(), mcp.Description("One sentence: what the thread is doing now (empty clears it) / 一句话：当前在做什么（传空则清空）")),
		mcp.WithString("thread_id", mcp.Description(descThreadID)),
	), h.wrap("set_current", h.setCurrent))

	s.AddTool(mcp.NewTool("set_status",
		mcp.WithRawOutputSchema(outputSchema[ThreadResult]()),
		mcp.WithDescription("Set thread status / 设置线程状态: active (working), blocked (waiting on something), done (finished)."+syncReminder+" / active 进行中，blocked 受阻，done 已完成。"),
		mcp.WithString("status", mcp.Required(), mcp.Description("Thread status / 线程状态"), mcp.Enum(registry.StatusActive, registry.StatusBlocked, registry.StatusDone)),
		mcp.WithString("thread_id", mcp.Description(descThreadID)),
	), h.wrap("set_status", h.setStatus))

	s.AddTool(mcp.NewTool("add_todo",
		mcp.WithRawOutputSchema(outputSchema[TodoResult]()),
		mcp.WithDescription("Add a todo / 添加待办. Appends one item (state todo) and returns its todo_id."+syncReminder+" / 追加一条待办（状态 todo），返回 todo_id。"),
		mcp.WithString("text", mcp.Required(), mcp.Description("Todo text / 待办内容")),
		mcp.WithString("thread_id", mcp.Description(descThreadID)),
	), h.wrap("add_todo", h.addTodo))

	s.AddTool(mcp.NewTool("update_todo",
		mcp.WithRawOutputSchema(outputSchema[TodoResult]()),
		mcp.WithDescription("Update one todo / 修改一条待办. Changes only the given item's text and/or state; other items are untouched."+syncReminder+" / 只改指定条目的 text 和/或 state，不影响其他条目。"),
		mcp.WithString("todo_id", mcp.Required(), mcp.Description("Todo ID / 待办 ID")),
		mcp.WithString("text", mcp.Description("New text / 新内容")),
		mcp.WithString("state", mcp.Description(descTodoState), mcp.Enum(registry.TodoTodo, registry.TodoDoing, registry.TodoDone)),
		mcp.WithString("thread_id", mcp.Description(descThreadID)),
	), h.wrap("update_todo", h.updateTodo))

	s.AddTool(mcp.NewTool("remove_todo",
		mcp.WithRawOutputSchema(outputSchema[TodoResult]()),
		mcp.WithDescription("Remove one todo / 删除一条待办. Use for items that are no longer relevant (mark finished items done instead)."+syncReminder+" / 用于不再需要的条目（已完成的请用 update_todo 标记 done）。"),
		mcp.WithString("todo_id", mcp.Required(), mcp.Description("Todo ID / 待办 ID")),
		mcp.WithString("thread_id", mcp.Description(descThreadID)),
	), h.wrap("remove_todo", h.removeTodo))

	s.AddTool(mcp.NewTool("hide_self",
		mcp.WithRawOutputSchema(outputSchema[ThreadResult]()),
		mcp.WithDescription("Check out (hide my thread) / 下线（隐藏自己）. Thread token only. Call when you are leaving the project. Calling any tool again with the same token un-hides the thread automatically. / 仅线程 token。退出项目时调用。之后用同一 token 再调用任何工具会自动取消隐藏。"),
	), h.wrap("hide_self", h.hideSelf))
}
