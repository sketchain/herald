package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/sketchain/litmus/internal/registry"
	"github.com/sketchain/litmus/internal/store"
)

func errorsAsRegistry(err error) (*registry.Error, bool) {
	return errors.AsType[*registry.Error](err)
}

// optString returns the argument only if the caller passed it (even empty).
func optString(req mcp.CallToolRequest, key string) *string {
	v, ok := req.GetArguments()[key]
	if !ok || v == nil {
		return nil
	}
	s, ok := v.(string)
	if !ok {
		s = fmt.Sprint(v)
	}
	return &s
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

func statusIcon(status string) string {
	switch status {
	case registry.StatusActive:
		return "🟢"
	case registry.StatusBlocked:
		return "🔴"
	case registry.StatusDone:
		return "✅"
	default:
		return "•"
	}
}

func todoIcon(state string) string {
	switch state {
	case registry.TodoDoing:
		return "[~]"
	case registry.TodoDone:
		return "[x]"
	default:
		return "[ ]"
	}
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// actorLabel renders an actor for Claude. The owner editing on iOS is shown
// as the user, not as a client.
func actorLabel(actor string) string {
	switch {
	case actor == "":
		return "-"
	case registry.IsUserActor(actor):
		return "用户（iOS）/ user (iOS)"
	case actor == "main":
		return "主线程 / main"
	case strings.HasPrefix(actor, "main:"):
		c := strings.TrimPrefix(actor, "main:")
		return "主线程（" + c + "）/ main (" + c + ")"
	case strings.HasPrefix(actor, "thread:"):
		return "线程 / thread " + strings.TrimPrefix(actor, "thread:")
	case strings.HasPrefix(actor, "project:"):
		n := strings.TrimPrefix(actor, "project:")
		return "项目 token（" + n + "）/ project token (" + n + ")"
	default:
		return actor
	}
}

// userEditNote flags a latest change made by the owner on iOS, so that the
// reading Claude knows the user changed it by hand.
func userEditNote(actor string, at time.Time) string {
	if !registry.IsUserActor(actor) {
		return ""
	}
	return fmt.Sprintf("✏️ 用户在 iOS 上手动修改过（%s）/ edited by the user on iOS (%s)", fmtTime(at), fmtTime(at))
}

func threadLine(t registry.ThreadSummary, withProject bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s `%s`", statusIcon(t.Thread.Status), t.Thread.Name, t.Thread.ID)
	if withProject {
		fmt.Fprintf(&b, " · 项目/project: %s", t.ProjectName)
	}
	fmt.Fprintf(&b, " · %s · 待办/todos %d/%d · %s", t.Thread.Status, t.TodosDone, t.TodosTotal, fmtTime(t.Thread.UpdatedAt))
	if t.Thread.Hidden {
		b.WriteString(" · 🙈 hidden")
	}
	fmt.Fprintf(&b, " · 修改/by %s", actorLabel(t.Thread.UpdatedBy))
	fmt.Fprintf(&b, "\n   ↳ %s", orDash(t.Thread.Current))
	if note := userEditNote(t.Thread.UpdatedBy, t.Thread.UpdatedAt); note != "" {
		b.WriteString("\n   " + note)
	}
	return b.String()
}

func writeTodos(b *strings.Builder, todos []store.Todo) {
	done := 0
	for _, td := range todos {
		if td.State == registry.TodoDone {
			done++
		}
	}
	fmt.Fprintf(b, "\n待办 / Todos (%d/%d)\n", done, len(todos))
	if len(todos) == 0 {
		b.WriteString("(none / 无)\n")
	}
	for _, td := range todos {
		fmt.Fprintf(b, "%s %s `%s`\n", todoIcon(td.State), td.Text, td.ID)
	}
}

func writeThreadHeader(b *strings.Builder, d *registry.ThreadDetail) {
	t := d.Thread
	fmt.Fprintf(b, "🧵 %s `%s`\n", t.Name, t.ID)
	fmt.Fprintf(b, "• 项目 / Project: %s\n", d.ProjectName)
	fmt.Fprintf(b, "• 状态 / Status: %s %s\n", statusIcon(t.Status), t.Status)
	fmt.Fprintf(b, "• 当前 / Current: %s\n", orDash(t.Current))
	if t.Hidden {
		b.WriteString("• 🙈 已隐藏 / hidden\n")
	}
	fmt.Fprintf(b, "• 创建 / Created: %s · 更新 / Updated: %s\n", fmtTime(t.CreatedAt), fmtTime(t.UpdatedAt))
	fmt.Fprintf(b, "• 最近修改 / Last modified by: %s\n", actorLabel(t.UpdatedBy))
	if note := userEditNote(t.UpdatedBy, t.UpdatedAt); note != "" {
		b.WriteString(note + "\n")
	}
}

// --- Main thread handlers ---

func (h *handlers) createProject(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	p, token, err := h.reg.CreateProject(ctx, who, req.GetString("name", ""), req.GetString("description", ""))
	if err != nil {
		return "", nil, err
	}
	text := fmt.Sprintf("✅ 项目已创建 / Project created\n\n• ID: %s\n• Name: %s\n• 项目 token / Project token: %s\n\n⚠️ token 只显示这一次，请妥善保存 / The token is shown only once — store it now.\n💡 把它交给要在本项目下工作的 agent，用于调用 open_thread / Give it to agents that should call open_thread in this project.",
		p.ID, p.Name, token)
	return text, ProjectTokenResult{Project: projectOut(p), ProjectToken: token}, nil
}

func (h *handlers) rotateProjectToken(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	p, token, err := h.reg.RotateProjectToken(ctx, who, req.GetString("project", ""))
	if err != nil {
		return "", nil, err
	}
	text := fmt.Sprintf("🔄 项目 token 已轮换 / Project token rotated\n\n• Project: %s (%s)\n• 新 token / New token: %s\n\n⚠️ 旧 token 已立即失效，新 token 只显示这一次 / The old token is revoked; the new one is shown only once.",
		p.Name, p.ID, token)
	return text, ProjectTokenResult{Project: projectOut(p), ProjectToken: token}, nil
}

func (h *handlers) updateProjectInfo(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	p, err := h.reg.UpdateProjectInfo(ctx, who, req.GetString("project", ""), registry.ProjectPatch{
		Name:        optString(req, "name"),
		Description: optString(req, "description"),
		Goal:        optString(req, "goal"),
		Direction:   optString(req, "direction"),
		Decisions:   optString(req, "decisions"),
	})
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("✅ 项目信息已更新 / Project info updated: %s (%s)", p.Name, p.ID), ProjectResult{Project: projectOut(p)}, nil
}

func (h *handlers) projectOverview(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	ref := strings.TrimSpace(req.GetString("project", ""))
	if ref == "" {
		return h.allProjects(ctx, who)
	}
	includeHidden := req.GetBool("include_hidden", false)
	d, err := h.reg.ProjectOverview(ctx, who, ref, includeHidden)
	if err != nil {
		return "", nil, err
	}
	ps := d.Summary
	p := ps.Project
	var b strings.Builder
	fmt.Fprintf(&b, "📁 %s `%s`\n%s\n", p.Name, p.ID, orDash(p.Description))
	fmt.Fprintf(&b, "最近修改 / Last modified: %s · %s\n", actorLabel(p.UpdatedBy), fmtTime(p.UpdatedAt))
	if note := userEditNote(p.UpdatedBy, p.UpdatedAt); note != "" {
		b.WriteString(note + "\n")
	}
	fmt.Fprintf(&b, "\n## 目标 / Goal\n%s\n", orDash(p.Goal))
	fmt.Fprintf(&b, "\n## 方向 / Direction\n%s\n", orDash(p.Direction))
	fmt.Fprintf(&b, "\n## 决策 / Decisions\n%s\n", orDash(p.Decisions))
	fmt.Fprintf(&b, "\n## 线程 / Threads (%d", len(d.Threads))
	if ps.Hidden > 0 {
		if includeHidden {
			fmt.Fprintf(&b, "，含 %d 个已隐藏 / incl. %d hidden", ps.Hidden, ps.Hidden)
		} else {
			fmt.Fprintf(&b, "，另有 %d 个已隐藏 / +%d hidden", ps.Hidden, ps.Hidden)
		}
	}
	b.WriteString(")\n")
	if len(d.Threads) == 0 {
		b.WriteString("(none / 无)\n")
	}
	for _, t := range d.Threads {
		b.WriteString(threadLine(t, false) + "\n")
	}
	detail := ProjectDetailOut{
		ProjectSummaryOut: projectSummaryOut(ps),
		Goal:              p.Goal, Direction: p.Direction, Decisions: p.Decisions,
		IncludeHidden: includeHidden,
		Threads:       threadsOut(d.Threads),
	}
	return b.String(), OverviewResult{Scope: "project", Project: &detail}, nil
}

func (h *handlers) allProjects(ctx context.Context, who *registry.Identity) (string, any, error) {
	list, err := h.reg.Overview(ctx, who)
	if err != nil {
		return "", nil, err
	}
	projects := make([]ProjectSummaryOut, 0, len(list))
	for _, ps := range list {
		projects = append(projects, projectSummaryOut(ps))
	}
	structured := OverviewResult{Scope: "all", Projects: &projects}
	if len(list) == 0 {
		return "📭 还没有项目，用 create_project 新建 / No projects yet — use create_project.", structured, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "📊 项目总览 / Projects (%d)\n\n", len(list))
	for _, ps := range list {
		fmt.Fprintf(&b, "📁 %s `%s`\n", ps.Project.Name, ps.Project.ID)
		fmt.Fprintf(&b, "   线程/threads %d (🟢 %d active · 🔴 %d blocked · ✅ %d done", ps.Threads, ps.Active, ps.Blocked, ps.Done)
		if ps.Hidden > 0 {
			fmt.Fprintf(&b, " · 🙈 %d hidden", ps.Hidden)
		}
		fmt.Fprintf(&b, ") · 待办/todos %d/%d · 更新/updated %s · 修改/by %s\n", ps.TodosDone, ps.TodosTotal, fmtTime(ps.LastUpdated), actorLabel(ps.LastUpdatedBy))
		if note := userEditNote(ps.LastUpdatedBy, ps.LastUpdated); note != "" {
			b.WriteString("   " + note + "\n")
		}
	}
	b.WriteString("\n💡 project_overview(project) 查看单个项目 / for one project's details.")
	return b.String(), structured, nil
}

func (h *handlers) listThreads(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	list, err := h.reg.ListThreads(ctx, who, req.GetString("project", ""), req.GetString("status", ""), req.GetBool("include_hidden", false))
	if err != nil {
		return "", nil, err
	}
	structured := ThreadsResult{Threads: threadsOut(list)}
	if len(list) == 0 {
		return "📭 没有匹配的线程 / No matching threads.", structured, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🧵 线程 / Threads (%d)\n\n", len(list))
	for _, t := range list {
		b.WriteString(threadLine(t, true) + "\n")
	}
	return b.String(), structured, nil
}

func (h *handlers) getThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	d, err := h.reg.GetThread(ctx, who, req.GetString("thread_id", ""))
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	writeThreadHeader(&b, d)
	writeTodos(&b, d.Todos)
	fmt.Fprintf(&b, "\n最近变更 / Recent events (%d)\n", len(d.Events))
	for _, e := range d.Events {
		fmt.Fprintf(&b, "• %s %s %s", fmtTime(e.CreatedAt), actorLabel(e.Actor), e.Action)
		if e.Before != "" || e.After != "" {
			fmt.Fprintf(&b, ": %q → %q", e.Before, e.After)
		}
		b.WriteString("\n")
	}
	return b.String(), ThreadDetailResult{Thread: threadDetailOut(d)}, nil
}

func (h *handlers) renameThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	t, err := h.reg.RenameThread(ctx, who, req.GetString("thread_id", ""), req.GetString("name", ""))
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("✅ 已重命名 / Renamed: `%s` → %s", t.Thread.ID, t.Thread.Name), ThreadResult{Thread: threadOut(*t)}, nil
}

func (h *handlers) hideThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	t, err := h.reg.SetHidden(ctx, who, req.GetString("thread_id", ""), true)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("🙈 已隐藏 / Hidden: %s `%s`", t.Thread.Name, t.Thread.ID), ThreadResult{Thread: threadOut(*t)}, nil
}

func (h *handlers) unhideThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	t, err := h.reg.SetHidden(ctx, who, req.GetString("thread_id", ""), false)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("👀 已取消隐藏 / Unhidden: %s `%s`", t.Thread.Name, t.Thread.ID), ThreadResult{Thread: threadOut(*t)}, nil
}

// --- Project token handler ---

func (h *handlers) openThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	t, p, token, err := h.reg.OpenThread(ctx, who, req.GetString("project", ""), req.GetString("name", ""))
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "✅ 线程已登记 / Thread opened\n\n• thread_id: %s\n• Name: %s\n• Project: %s\n• 线程 token / Thread token: %s\n\n", t.ID, t.Name, p.Name, token)
	b.WriteString("⚠️ token 只显示这一次，请妥善保存 / The token is shown only once — store it now.\n")
	b.WriteString("💡 之后请用线程 token 连接本服务，并在完成任务或待办变化时调用 set_current / set_status / add_todo / update_todo 同步。\n")
	b.WriteString("   From now on connect with the thread token and sync via set_current / set_status / add_todo / update_todo whenever you finish a task or your todos change.\n")
	if h.mcpURL != "" {
		fmt.Fprintf(&b, "\n   claude mcp add --transport http status %s --header \"Authorization: Bearer %s\"\n", h.mcpURL, token)
	}
	structured := OpenThreadResult{
		Thread:      threadOut(registry.ThreadSummary{Thread: *t, ProjectName: p.Name}),
		ThreadToken: token,
		MCPURL:      h.mcpURL,
	}
	return b.String(), structured, nil
}

// --- Thread token handlers ---

func (h *handlers) getMyThread(ctx context.Context, who *registry.Identity, _ mcp.CallToolRequest) (string, any, error) {
	d, err := h.reg.MyThread(ctx, who)
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	writeThreadHeader(&b, d)
	writeTodos(&b, d.Todos)
	return b.String(), ThreadDetailResult{Thread: threadDetailOut(d)}, nil
}

func (h *handlers) setCurrent(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	t, err := h.reg.SetCurrent(ctx, who, req.GetString("thread_id", ""), req.GetString("text", ""))
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("✅ 当前 / Current (%s): %s", t.Thread.ID, orDash(t.Thread.Current)), ThreadResult{Thread: threadOut(*t)}, nil
}

func (h *handlers) setStatus(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	t, err := h.reg.SetStatus(ctx, who, req.GetString("thread_id", ""), req.GetString("status", ""))
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("✅ 状态 / Status (%s): %s %s", t.Thread.ID, statusIcon(t.Thread.Status), t.Thread.Status), ThreadResult{Thread: threadOut(*t)}, nil
}

func todoResult(ch *registry.TodoChange) TodoResult {
	return TodoResult{Todo: todoOut(ch.Todo), Thread: threadOut(ch.Thread)}
}

func (h *handlers) addTodo(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	ch, err := h.reg.AddTodo(ctx, who, req.GetString("thread_id", ""), req.GetString("text", ""))
	if err != nil {
		return "", nil, err
	}
	td := ch.Todo
	return fmt.Sprintf("✅ 已添加待办 / Todo added\n• todo_id: %s\n• %s %s", td.ID, todoIcon(td.State), td.Text), todoResult(ch), nil
}

func (h *handlers) updateTodo(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	ch, err := h.reg.UpdateTodo(ctx, who, req.GetString("thread_id", ""), req.GetString("todo_id", ""),
		optString(req, "text"), optString(req, "state"))
	if err != nil {
		return "", nil, err
	}
	td := ch.Todo
	return fmt.Sprintf("✅ 待办已更新 / Todo updated\n• %s %s `%s`", todoIcon(td.State), td.Text, td.ID), todoResult(ch), nil
}

func (h *handlers) removeTodo(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, any, error) {
	ch, err := h.reg.RemoveTodo(ctx, who, req.GetString("thread_id", ""), req.GetString("todo_id", ""))
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("🗑️ 待办已删除 / Todo removed: %s `%s`", ch.Todo.Text, ch.Todo.ID), todoResult(ch), nil
}

func (h *handlers) hideSelf(ctx context.Context, who *registry.Identity, _ mcp.CallToolRequest) (string, any, error) {
	t, err := h.reg.HideSelf(ctx, who)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("👋 已下线（隐藏）/ Checked out (hidden): %s `%s`\n再次用同一 token 调用任何工具会自动取消隐藏 / Calling any tool again with this token un-hides the thread.", t.Thread.Name, t.Thread.ID), ThreadResult{Thread: threadOut(*t)}, nil
}
