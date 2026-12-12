# CLAUDE.md — Litmus 项目规则

> 每次开工前完整读一遍。这里的规则优先于你的默认习惯。

## 一、硬性规则

- **汇报用中文**（思考可以用英文）。
- **分支**：日常开发基于 `dev`。从 `dev` 拉 `feat/…`、`fix/…`、`refactor/…` 分支，PR 的目标分支是 `dev`。不要直接 push 到 `dev` 或 `main`，也不要自己合并 PR（由仓库所有者合并）。push 自己的功能分支、开 PR 是允许的。
- **commit**：Conventional Commits（`feat:`、`fix:`、`refactor:`、`test:`、`chore:`、`docs:`、`ci:`），英文，简洁。每个 commit message 末尾单独一行（放在 trailer 区）：
  `Co-authored-by: sketchain <176921327+sketchain@users.noreply.github.com>`
- **CI 等待与监控**：push 之后等 CI、看 CI 结果这类等待，一律开 subagent、用 Sonnet 去做，确认真的跑完了再返回结果。其他与当前任务无关、又吃不上 cache 的等待类事情也交给 subagent。
- **禁止订阅**：除非超级有必要，主会话禁止订阅任何东西（包括 PR 动态订阅）。如果平台自动订阅了，立刻退订。
- **零 CGO**：所有代码必须能在 `CGO_ENABLED=0` 下编译。
- commit 之前跑 `make lint` 和 `make test`，只提交能通过的代码。
- 改 SQLite schema 必须在 `internal/store/migrations.go` 里加迁移，不能直接改已有的建表语句。

## 二、项目是什么

Litmus 是一个自托管的**多 agent 工作状态登记服务**：单个 Go 二进制 + SQLite，对外只提供一个 MCP（Streamable HTTP）端点 `/mcp`。最早 fork 自 btouchard/herald，原来那套"从 Chat 远程执行 Claude Code"的功能已经全部删掉。

数据层级是「项目 → 线程 → 待办」：
- **项目**：name、description、项目层内容（goal / direction / decisions，markdown）、项目 token。项目层内容只给主线程和仓库所有者看。
- **线程**：一定属于某个项目。字段有 name、current（一句话：当前在做什么）、status（active / blocked / done）、hidden、线程 token。
- **待办**：属于线程。字段有 text、state（todo / doing / done）、排序。按条目增删改，从不整份覆盖。
- **event**：每次写操作在同一个事务里追加一条（谁、什么操作、改前/改后摘要、时间），只用于查历史。

调用方身份，都走 `/mcp`，按 `Authorization: Bearer` 区分：
1. **主线程**：OAuth 2.1 + PKCE 拿到的 token。拥有全部权限。claude.ai 通过 Custom Connector 接入，Litmus-iOS App 也走 OAuth，用的是另一个 client。
2. **项目 token（`pt_…`）**：只能调 `open_thread`，在本项目下新建线程，不能读任何东西。
3. **线程 token（`tt_…`）**：只能读写自己这个线程。看不到项目层内容，也看不到同项目的其他线程。线程被隐藏后，用自己的 token 调用任意工具会自动取消隐藏（这是唯一的"认领"方式）。`tools/list`、心跳这类协议请求不触发。

token 规则：`pt_` / `tt_` + 32 字节 crypto/rand 的 base64url。库里只存 SHA-256，明文只在生成时返回一次。

## 三、架构

```
claude.ai / Litmus-iOS ─ OAuth Bearer ─┐
Agent（如 Claude Code） ─ pt_ / tt_ ───┼→ 反向代理（TLS，可挂在子路径下）
                                       └→ Litmus
                                            → router（public_url 路径前缀、OAuth 发现）
                                            → middleware BearerAuth（把身份放进 context）
                                            → MCP 工具（权限矩阵）
                                            → registry.Service（业务规则与权限）
                                            → store（SQLite，modernc）
```

目录：
- `cmd/litmus/main.go`：入口，只在这里做组装（wiring）
- `internal/config`：YAML + 环境变量 + 默认值
- `internal/auth`：OAuth 2.1 + PKCE、JWT、client secret
- `internal/store`：SQLite（`sqlite.go` 放 OAuth 相关，`registry.go` 放项目/线程/待办/event，`migrations.go` 放迁移）。store 不知道 MCP 和权限的存在。
- `internal/registry`：`identity.go` 管身份和 token，`service.go` 管业务规则和权限
- `internal/mcp`：`server.go`、`tools.go`（工具定义 + `toolRoles` 权限表）、`handlers.go`（处理逻辑 + 返回格式）、`middleware/`
- `internal/router`：HTTP 路由、路径前缀、OAuth 发现端点

依赖方向：router → auth / mcp/middleware；mcp → registry；registry → store；store 只依赖 sqlite 驱动。

## 四、部署约定

- 典型部署是挂在反向代理后面的子路径下，例如 `public_url: https://mcp.icmp.day/status`，这时 MCP 端点是 `…/status/mcp`。`/mcp`、OAuth 各端点和 `.well-known` 元数据（RFC 9728 / RFC 8414）都必须正确带上路径前缀。涉及路由的改动，必须保证子路径测试仍然通过。
- 裸机部署默认监听 `127.0.0.1`，由反向代理对外暴露并终止 TLS。容器里需要监听 `0.0.0.0`，这是允许的；文档里要写清楚：容器的端口映射建议绑到宿主机的 `127.0.0.1`。
- 配置文件默认在 `~/.config/litmus/litmus.yaml`，环境变量前缀 `LITMUS_`，secret 只能放在环境变量或 secret 文件里，不能写死在 YAML 里。
- Docker 镜像发布到 Docker Hub 的 `sketchill/litmus`（注意用户名是 sketchill，不是 sketchain）。

## 五、MCP 约定

- 工具描述和参数描述一律中英双语，例如 `"Create a project / 新建项目"`。描述里要写清楚什么时候调用；线程侧工具要写明「完成任务或待办有变化时调用同步」。
- 每个工具的返回同时包含两份：
  - **文本**：给 Claude 读，可以用 emoji 和列表。
  - **`structuredContent`**：给程序读的 JSON，带 `outputSchema`。Litmus-iOS 只读这一份，所以它的字段是**对外契约**：只能加字段，不能改名或删字段；要做破坏性修改，必须同时改 Litmus-iOS。
- 错误：文本格式是 `❌ [code] 中英双语说明`，code 是 `forbidden`、`not_found`、`invalid_argument`、`conflict` 之一；`structuredContent` 里同时给出 `{code, message}`，并设置 `isError`。
- 越权调用一律返回明确的 `forbidden`，不能静默忽略。新增任何操作，都要同时在 `registry.Service` 里做权限检查、在 `toolRoles` 里登记，并在权限矩阵测试（`internal/router/router_test.go`）里覆盖。

## 六、Go 约定（Go 1.26）

- 依赖只有 chi、mcp-go（mark3labs）、modernc.org/sqlite、google/uuid、yaml.v3、testify。加新依赖必须有充分理由。禁止 ORM、zerolog、zap、logrus、gorilla/mux，以及任何需要 CGO 的包。
- 日志一律用 `log/slog`。
- 指针初始化用 `new(expr)`；错误匹配用 `errors.AsType[E]`，不用 `errors.As`。
- 错误必须处理，不能用 `_` 吞掉。包装时只用一次 `%w`。错误要么记日志、要么返回，不要两样都做。生产代码里不用 `panic`。
- 接口定义在使用方，1–3 个方法。不要建 `utils` / `helpers` / `common` 这类大杂烩包。
- 文件名用 `snake_case.go`；测试文件和被测代码放在同一目录，命名为 `*_test.go`。
- ID 格式：前缀 + 12 位随机 hex（`prj_…`、`thr_…`、`todo_…`）。

## 七、测试

- 测行为，不测实现；不写没有价值的琐碎测试。
- 多个用例用表驱动；测试函数命名 `TestXxx_WhenCondition_ThenResult`。
- 必须一直覆盖到的：权限矩阵（三种身份 × 每个工具，通过真实 HTTP 调用）、token 只存哈希 / 轮换后旧 token 失效 / 线程 token 回来自动取消隐藏、待办按条目修改不影响其他条目、event 正确追加、子路径部署下的 OAuth 发现 + 授权 + 换 token + `/mcp` 全流程。
- 常用命令：`make build`、`make test`（带 race detector）、`make vet`、`make lint`。
