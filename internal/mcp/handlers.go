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
	fmt.Fprintf(&b, "\n   ↳ %s", orDash(t.Thread.Current))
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
}

// --- Main thread handlers ---

func (h *handlers) createProject(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	p, token, err := h.reg.CreateProject(ctx, who, req.GetString("name", ""), req.GetString("description", ""))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✅ 项目已创建 / Project created\n\n• ID: %s\n• Name: %s\n• 项目 token / Project token: %s\n\n⚠️ token 只显示这一次，请妥善保存 / The token is shown only once — store it now.\n💡 把它交给要在本项目下工作的 agent，用于调用 open_thread / Give it to agents that should call open_thread in this project.",
		p.ID, p.Name, token), nil
}

func (h *handlers) rotateProjectToken(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	p, token, err := h.reg.RotateProjectToken(ctx, who, req.GetString("project", ""))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("🔄 项目 token 已轮换 / Project token rotated\n\n• Project: %s (%s)\n• 新 token / New token: %s\n\n⚠️ 旧 token 已立即失效，新 token 只显示这一次 / The old token is revoked; the new one is shown only once.",
		p.Name, p.ID, token), nil
}

func (h *handlers) updateProjectInfo(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	p, err := h.reg.UpdateProjectInfo(ctx, who, req.GetString("project", ""),
		optString(req, "goal"), optString(req, "direction"), optString(req, "decisions"))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✅ 项目信息已更新 / Project info updated: %s (%s)", p.Name, p.ID), nil
}

func (h *handlers) projectOverview(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	ref := strings.TrimSpace(req.GetString("project", ""))
	if ref == "" {
		return h.allProjects(ctx, who)
	}
	d, err := h.reg.ProjectOverview(ctx, who, ref)
	if err != nil {
		return "", err
	}
	p := d.Project
	var b strings.Builder
	fmt.Fprintf(&b, "📁 %s `%s`\n%s\n", p.Name, p.ID, orDash(p.Description))
	fmt.Fprintf(&b, "\n## 目标 / Goal\n%s\n", orDash(p.Goal))
	fmt.Fprintf(&b, "\n## 方向 / Direction\n%s\n", orDash(p.Direction))
	fmt.Fprintf(&b, "\n## 决策 / Decisions\n%s\n", orDash(p.Decisions))
	fmt.Fprintf(&b, "\n## 线程 / Threads (%d", len(d.Threads))
	if d.Hidden > 0 {
		fmt.Fprintf(&b, "，另有 %d 个已隐藏 / +%d hidden", d.Hidden, d.Hidden)
	}
	b.WriteString(")\n")
	if len(d.Threads) == 0 {
		b.WriteString("(none / 无)\n")
	}
	for _, t := range d.Threads {
		b.WriteString(threadLine(t, false) + "\n")
	}
	return b.String(), nil
}

func (h *handlers) allProjects(ctx context.Context, who *registry.Identity) (string, error) {
	list, err := h.reg.Overview(ctx, who)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "📭 还没有项目，用 create_project 新建 / No projects yet — use create_project.", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "📊 项目总览 / Projects (%d)\n\n", len(list))
	for _, ps := range list {
		fmt.Fprintf(&b, "📁 %s `%s`\n", ps.Project.Name, ps.Project.ID)
		fmt.Fprintf(&b, "   线程/threads %d (🟢 %d active · 🔴 %d blocked · ✅ %d done", ps.Threads, ps.Active, ps.Blocked, ps.Done)
		if ps.Hidden > 0 {
			fmt.Fprintf(&b, " · 🙈 %d hidden", ps.Hidden)
		}
		fmt.Fprintf(&b, ") · 待办/todos %d/%d · 更新/updated %s\n", ps.TodosDone, ps.TodosTotal, fmtTime(ps.LastUpdated))
	}
	b.WriteString("\n💡 project_overview(project) 查看单个项目 / for one project's details.")
	return b.String(), nil
}

func (h *handlers) listThreads(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	list, err := h.reg.ListThreads(ctx, who, req.GetString("project", ""), req.GetString("status", ""), req.GetBool("include_hidden", false))
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "📭 没有匹配的线程 / No matching threads.", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🧵 线程 / Threads (%d)\n\n", len(list))
	for _, t := range list {
		b.WriteString(threadLine(t, true) + "\n")
	}
	return b.String(), nil
}

func (h *handlers) getThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	d, err := h.reg.GetThread(ctx, who, req.GetString("thread_id", ""))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	writeThreadHeader(&b, d)
	writeTodos(&b, d.Todos)
	fmt.Fprintf(&b, "\n最近变更 / Recent events (%d)\n", len(d.Events))
	for _, e := range d.Events {
		fmt.Fprintf(&b, "• %s %s %s", fmtTime(e.CreatedAt), e.Actor, e.Action)
		if e.Before != "" || e.After != "" {
			fmt.Fprintf(&b, ": %q → %q", e.Before, e.After)
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

func (h *handlers) renameThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	t, err := h.reg.RenameThread(ctx, who, req.GetString("thread_id", ""), req.GetString("name", ""))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✅ 已重命名 / Renamed: `%s` → %s", t.ID, t.Name), nil
}

func (h *handlers) hideThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	t, err := h.reg.SetHidden(ctx, who, req.GetString("thread_id", ""), true)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("🙈 已隐藏 / Hidden: %s `%s`", t.Name, t.ID), nil
}

func (h *handlers) unhideThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	t, err := h.reg.SetHidden(ctx, who, req.GetString("thread_id", ""), false)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("👀 已取消隐藏 / Unhidden: %s `%s`", t.Name, t.ID), nil
}

// --- Project token handler ---

func (h *handlers) openThread(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	t, p, token, err := h.reg.OpenThread(ctx, who, req.GetString("project", ""), req.GetString("name", ""))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "✅ 线程已登记 / Thread opened\n\n• thread_id: %s\n• Name: %s\n• Project: %s\n• 线程 token / Thread token: %s\n\n", t.ID, t.Name, p.Name, token)
	b.WriteString("⚠️ token 只显示这一次，请妥善保存 / The token is shown only once — store it now.\n")
	b.WriteString("💡 之后请用线程 token 连接本服务，并在完成任务或待办变化时调用 set_current / set_status / add_todo / update_todo 同步。\n")
	b.WriteString("   From now on connect with the thread token and sync via set_current / set_status / add_todo / update_todo whenever you finish a task or your todos change.\n")
	if h.mcpURL != "" {
		fmt.Fprintf(&b, "\n   claude mcp add --transport http status %s --header \"Authorization: Bearer %s\"\n", h.mcpURL, token)
	}
	return b.String(), nil
}

// --- Thread token handlers ---

func (h *handlers) getMyThread(ctx context.Context, who *registry.Identity, _ mcp.CallToolRequest) (string, error) {
	d, err := h.reg.MyThread(ctx, who)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	writeThreadHeader(&b, d)
	writeTodos(&b, d.Todos)
	return b.String(), nil
}

func (h *handlers) setCurrent(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	t, err := h.reg.SetCurrent(ctx, who, req.GetString("thread_id", ""), req.GetString("text", ""))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✅ 当前 / Current (%s): %s", t.ID, orDash(t.Current)), nil
}

func (h *handlers) setStatus(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	t, err := h.reg.SetStatus(ctx, who, req.GetString("thread_id", ""), req.GetString("status", ""))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✅ 状态 / Status (%s): %s %s", t.ID, statusIcon(t.Status), t.Status), nil
}

func (h *handlers) addTodo(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	td, err := h.reg.AddTodo(ctx, who, req.GetString("thread_id", ""), req.GetString("text", ""))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✅ 已添加待办 / Todo added\n• todo_id: %s\n• %s %s", td.ID, todoIcon(td.State), td.Text), nil
}

func (h *handlers) updateTodo(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	td, err := h.reg.UpdateTodo(ctx, who, req.GetString("thread_id", ""), req.GetString("todo_id", ""),
		optString(req, "text"), optString(req, "state"))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✅ 待办已更新 / Todo updated\n• %s %s `%s`", todoIcon(td.State), td.Text, td.ID), nil
}

func (h *handlers) removeTodo(ctx context.Context, who *registry.Identity, req mcp.CallToolRequest) (string, error) {
	td, err := h.reg.RemoveTodo(ctx, who, req.GetString("thread_id", ""), req.GetString("todo_id", ""))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("🗑️ 待办已删除 / Todo removed: %s `%s`", td.Text, td.ID), nil
}

func (h *handlers) hideSelf(ctx context.Context, who *registry.Identity, _ mcp.CallToolRequest) (string, error) {
	t, err := h.reg.HideSelf(ctx, who)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("👋 已下线（隐藏）/ Checked out (hidden): %s `%s`\n再次用同一 token 调用任何工具会自动取消隐藏 / Calling any tool again with this token un-hides the thread.", t.Name, t.ID), nil
}
