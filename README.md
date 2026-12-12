# Litmus · 多 agent 工作状态登记服务

> 最早 fork 自 [btouchard/herald](https://github.com/btouchard/herald)，原来「从 Chat 远程执行 Claude Code」的功能已全部删除，现已改名为 Litmus（Go module `github.com/sketchain/litmus`）。

## 是什么

一个自托管的 MCP（Model Context Protocol）服务：**单个 Go 二进制 + SQLite**（modernc.org/sqlite，零 CGO），通过 Streamable HTTP 暴露一个 `/mcp` 端点。

- 各个 **agent 线程**（例如分散在不同终端 / 机器上的 Claude Code 会话）通过 MCP 登记、更新自己在某个项目里「当前在做什么、状态、待办」。
- **主线程**（claude.ai，经 Custom Connector + OAuth 连入）统览所有项目和线程，必要时修改。
- 每次写操作都会追加一条变更记录（谁、什么操作、改前 → 改后、时间），用于查历史。

数据模型：

| 对象 | 字段 |
|---|---|
| 项目 project | id、name（唯一）、description、goal / direction / decisions（markdown）、项目 token、创建时间 |
| 线程 thread | id、所属项目（必填）、name、current（一句话，整体替换）、status（`active` / `blocked` / `done`）、hidden、线程 token、创建 / 更新时间 |
| 待办 todo | id、所属线程、text、state（`todo` / `doing` / `done`）、排序、更新时间 |
| 变更 event | 项目、线程、actor、action、before、after、时间 |

## 三种身份

三种身份共用同一个 `/mcp` 端点，按 `Authorization: Bearer <token>` 区分：

| 身份 | token | 能做什么 |
|---|---|---|
| 主线程 | OAuth 2.1 access token（claude.ai Custom Connector 自动获取） | 全部权限 |
| 项目 token | `pt_…`（`create_project` / `rotate_project_token` 返回） | **只能**调 `open_thread`，在本项目下新建线程；不能读任何东西 |
| 线程 token | `tt_…`（`open_thread` 返回） | **只能**读写自己这个线程（current / status / 待办 / 下线）；看不到项目层内容和其他线程 |

- 项目 / 线程 token 用 `crypto/rand` 生成（32 字节熵，base64url，带 `pt_` / `tt_` 前缀），**库里只存 SHA-256 哈希**，明文只在生成时返回一次。
- `rotate_project_token` 后旧项目 token 立即失效；已有线程 token 不受影响。
- 线程被隐藏（`hide_self` 或主线程 `hide_thread`）后，**用原线程 token 再调用任意工具**会自动取消隐藏——这是唯一的「认领」方式，线程之间不能互相接管。
  （只在工具调用时触发；`tools/list`、心跳等协议层请求不会触发，避免刚下线就被客户端的后台请求「拉回」。）
- 越权调用一律返回明确错误（`❌ [forbidden] …`），不会静默忽略。各身份调用 `tools/list` 只能看到自己能用的工具。

## 工具清单

所有工具及参数描述均为中英双语，并写明调用时机。

### 主线程

| 工具 | 说明 |
|---|---|
| `create_project(name, description?)` | 新建项目，返回项目 token（仅此一次） |
| `rotate_project_token(project)` | 生成新项目 token，旧的立即失效 |
| `update_project_info(project, goal?, direction?, decisions?)` | 传了的字段整体替换 |
| `project_overview(project?)` | 不传：所有项目的线程数、active/blocked/done 计数、待办完成比例、最近更新时间；传了：该项目的项目层内容 + 每个未隐藏线程一行（name / status / current / 待办 x/y / 更新时间） |
| `list_threads(project?, status?, include_hidden=false)` | 跨项目平铺列出线程 |
| `get_thread(thread_id)` | 线程详情 + 全部待办 + 最近 20 条变更 |
| `rename_thread(thread_id, name)` | 重命名线程 |
| `hide_thread(thread_id)` / `unhide_thread(thread_id)` | 隐藏 / 取消隐藏线程 |
| `open_thread(project, name?)` | 主线程也可直接替某项目开线程 |
| `set_current` / `set_status` / `add_todo` / `update_todo` / `remove_todo` | 同下方线程侧工具，额外传 `thread_id` 指定线程 |

`project` 参数可以填项目 ID 或项目名。

### 项目 token

| 工具 | 说明 |
|---|---|
| `open_thread(name?)` | 在 token 所属项目下建线程；不传 name 则自动生成「项目名-短随机串」；返回 `thread_id` + 线程 token（仅此一次） |

### 线程 token

| 工具 | 说明 |
|---|---|
| `get_my_thread()` | 自己的 current / status / 待办 |
| `set_current(text)` | 一句话描述当前在做什么（整体替换） |
| `set_status(status)` | `active` / `blocked` / `done` |
| `add_todo(text)` | 追加待办，返回 `todo_id` |
| `update_todo(todo_id, text?, state?)` | 按条目修改，不影响其他条目 |
| `remove_todo(todo_id)` | 删除一条待办 |
| `hide_self()` | 下线（隐藏自己）；之后用同一 token 调用任何工具会自动取消隐藏 |

线程 token 调线程侧工具时可省略 `thread_id`（默认自己）；若传了别的线程 ID，返回 `forbidden`。

### 权限矩阵

| 工具 | 主线程 | 项目 token | 线程 token |
|---|:-:|:-:|:-:|
| create_project / rotate_project_token / update_project_info | ✅ | ❌ | ❌ |
| project_overview / list_threads / get_thread | ✅ | ❌ | ❌ |
| rename_thread / hide_thread / unhide_thread | ✅ | ❌ | ❌ |
| open_thread | ✅（需 project） | ✅（仅本项目） | ❌ |
| get_my_thread / hide_self | ❌（用 get_thread / hide_thread） | ❌ | ✅ |
| set_current / set_status / add_todo / update_todo / remove_todo | ✅（需 thread_id） | ❌ | ✅（仅自己） |

## 配置与部署

### 获取

- **二进制**：[GitHub Releases](https://github.com/sketchain/litmus/releases)（linux / darwin × amd64 / arm64）。
- **Docker 镜像**：[`sketchill/litmus`](https://hub.docker.com/r/sketchill/litmus)（linux/amd64 + linux/arm64，tag 为版本号和 `latest`）。
- **从源码构建**：

```bash
make build        # CGO_ENABLED=0 go build → bin/litmus
make test         # go test ./... -race -count=1
make lint         # golangci-lint run（需用 Go ≥ 1.26 构建的 golangci-lint v2）
make docker       # 本地构建镜像 litmus:dev
./install.sh      # 可选：安装本地构建的 bin/litmus，并生成配置
```

### 配置

配置文件按顺序加载：`/etc/litmus/litmus.yaml` < `~/.config/litmus/litmus.yaml` < `./litmus.yaml` < `$LITMUS_CONFIG`，也可 `litmus serve --config <path>`。完整示例见 [`configs/litmus.example.yaml`](configs/litmus.example.yaml)。

环境变量优先级高于配置文件：

| 环境变量 | 对应配置 |
|---|---|
| `LITMUS_HOST` | `server.host`（默认 `127.0.0.1`） |
| `LITMUS_PORT` | `server.port`（默认 `8420`；`litmus health` 也读它） |
| `LITMUS_PUBLIC_URL` | `server.public_url` |
| `LITMUS_LOG_LEVEL` | `server.log_level` |
| `LITMUS_DB_PATH` | `database.path`（默认 `~/.config/litmus/litmus.db`） |
| `LITMUS_CLIENT_SECRET` | OAuth client secret（不设则使用配置目录下自动生成的 `secret` 文件） |

secret 只能放在环境变量或 secret 文件里，不要写进 YAML。

`server.host` 默认只监听本机。监听非回环地址（如 `0.0.0.0`）是允许的，启动时会打一条 warn 日志——请确保外部只能经由 TLS 反向代理访问。

子路径部署的最小配置（例：`https://mcp.icmp.day/status/`）：

```yaml
server:
  host: "127.0.0.1"
  port: 8420
  public_url: "https://mcp.icmp.day/status"   # 带路径前缀，结尾不要 /
auth:
  client_id: "litmus-claude-ai"
  # client secret 首次启动自动生成（或用 LITMUS_CLIENT_SECRET 指定）
database:
  path: "~/.config/litmus/litmus.db"
```

`public_url` 带路径时，以下地址都会带上前缀：

| 用途 | 地址 |
|---|---|
| MCP 端点 | `https://mcp.icmp.day/status/mcp` |
| 授权 / 换 token | `https://mcp.icmp.day/status/authorize`、`https://mcp.icmp.day/status/token` |
| RFC 9728 资源元数据 | `https://mcp.icmp.day/status/.well-known/oauth-protected-resource`（401 的 `WWW-Authenticate` 里指向这里），以及 `https://mcp.icmp.day/.well-known/oauth-protected-resource/status/mcp` |
| RFC 8414 授权服务器元数据 | `https://mcp.icmp.day/.well-known/oauth-authorization-server/status`，以及 `https://mcp.icmp.day/status/.well-known/oauth-authorization-server` |
| OpenID 发现兜底 | `https://mcp.icmp.day/status/.well-known/openid-configuration`、`https://mcp.icmp.day/.well-known/openid-configuration/status` |

服务对带前缀和已剥离前缀的请求都能正确路由，所以反向代理剥不剥前缀都可以。

### 反向代理

除了 `/status/` 本身，**建议把根路径下带 `/status` 后缀的三个 `.well-known` 地址也转发过来**：RFC 8414 / RFC 9728 规定的发现地址是在域名根部插入 `.well-known`，客户端会优先请求这些地址。它们带了 `/status` 后缀，不会和同域名下的其他服务冲突。

Caddy：

```caddy
mcp.icmp.day {
	@status path /status/* /.well-known/oauth-protected-resource/status* /.well-known/oauth-authorization-server/status /.well-known/openid-configuration/status
	handle @status {
		reverse_proxy 127.0.0.1:8420
	}
	# ... 同域名下的其他服务
}
```

nginx：

```nginx
location /status/ {
    proxy_pass http://127.0.0.1:8420;   # 不带 URI：保留原始路径
    proxy_http_version 1.1;
    proxy_buffering off;                 # Streamable HTTP / SSE
    proxy_read_timeout 1h;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
}
location ~ ^/\.well-known/(oauth-protected-resource|oauth-authorization-server|openid-configuration)/status(/.*)?$ {
    proxy_pass http://127.0.0.1:8420;
}
```

### 运行

```bash
litmus serve --config ~/.config/litmus/litmus.yaml
litmus check          # 校验配置
litmus health         # 本机健康检查（GET /health）
litmus rotate-secret  # 轮换 OAuth client secret（需重启，claude.ai 需重新连接）
litmus version        # 版本号、commit、构建时间
```

裸机部署推荐以 systemd 用户服务直接运行二进制（默认监听 `127.0.0.1`）。

### Docker

镜像内通过环境变量 `LITMUS_HOST=0.0.0.0` 在容器内监听所有地址（否则端口映射进不来），数据库默认在 `/data/litmus.db`，配置目录为 `/config`（`litmus.yaml` 可选，OAuth client secret 自动生成在这里，所以要可写）。

**端口映射请绑到宿主机的 `127.0.0.1`**，再由宿主机上的反向代理对外暴露并终止 TLS：

```yaml
# docker-compose.yml
services:
  litmus:
    image: sketchill/litmus:latest
    ports:
      - "127.0.0.1:8420:8420"
    volumes:
      - ./config:/config     # litmus.yaml + 自动生成的 secret（需可写）
      - ./data:/data         # SQLite 数据库
    environment:
      - LITMUS_LOG_LEVEL=info
      # - LITMUS_PUBLIC_URL=https://mcp.icmp.day/status
    restart: unless-stopped
```

```bash
mkdir -p config data
cp configs/litmus.example.yaml config/litmus.yaml   # 改 public_url
docker compose up -d
curl http://127.0.0.1:8420/health                   # {"status":"ok"}
docker compose logs litmus                          # 启动横幅里有 Client ID / Client Secret
```

镜像自带 `HEALTHCHECK`（容器内执行 `litmus health`）。容器以 root 运行（`scratch` 镜像，无 shell），宿主机的 `./config`、`./data` 目录由容器写入。

### 发版

`VERSION` 文件存 `主版本.次版本`（当前 `0.1`）。每次 push 到 `main`，[`release.yml`](.github/workflows/release.yml) 会：

1. 在已有 `v0.1.*` tag 的基础上把补丁号 +1（第一次是 `v0.1.0`），打 tag；
2. 用 goreleaser 建 GitHub Release（linux / darwin × amd64 / arm64 二进制，版本号注入 `litmus version`）；
3. 构建 linux/amd64 + linux/arm64 多架构镜像，推到 Docker Hub `sketchill/litmus`，tag 为版本号（如 `0.1.0`）和 `latest`。

要升主/次版本，改 `VERSION` 即可（如 `0.2` → 下次发 `v0.2.0`）。Docker Hub 凭据来自仓库 secrets `DOCKERHUB_USERNAME` / `DOCKERHUB_TOKEN`。

## 在 claude.ai 添加 Custom Connector（主线程）

1. 启动服务，启动横幅会打印 **URL**、**Client ID**、**Client Secret**（secret 也保存在配置目录下的 `secret` 文件中）。
2. claude.ai → Settings → Connectors → **Add custom connector**：
   - Name：随意（例如「工作状态」）
   - URL：`https://mcp.icmp.day/status/mcp`
   - 展开 **Advanced settings**，填 OAuth Client ID（默认 `litmus-claude-ai`）和 OAuth Client Secret。
3. 点 Connect，完成 OAuth 授权（服务端自动批准，安全性依赖 client secret + PKCE）。
4. 在对话里启用该 connector，例如：「用 project_overview 看一下所有项目」「新建项目 foo 并把项目 token 给我」。

## 给线程的接入说明

以 Claude Code 为例。主线程先 `create_project` 拿到项目 token（`pt_…`），交给要参与该项目的 agent。

**第一步：用项目 token 登记线程**

```bash
claude mcp add --transport http status-onboard https://mcp.icmp.day/status/mcp \
  --header "Authorization: Bearer pt_xxx"
```

在 Claude Code 里调用 `open_thread`（可传 `name`），返回 `thread_id` 和线程 token（`tt_…`，只显示一次，返回内容里附带了下一步的命令）。

**第二步：改用线程 token**

```bash
claude mcp remove status-onboard
claude mcp add --transport http status https://mcp.icmp.day/status/mcp \
  --header "Authorization: Bearer tt_xxx"
```

**第三步：保持同步**（可以把下面这段放进项目的 `CLAUDE.md`）

```markdown
## 工作状态同步
- 会话开始或上下文重置后，先调用 `get_my_thread` 找回自己的状态和待办。
- 开始一件事时 `set_current` 一句话说明；拆出的步骤用 `add_todo` 登记。
- 每完成一项任务、或待办有变化时，立即用 `update_todo` / `add_todo` / `remove_todo` 同步，并更新 `set_current`。
- 卡住时 `set_status blocked` 并在 current 里写清卡在哪；做完 `set_status done`。
- 离开项目时调用 `hide_self`；以后用同一 token 回来会自动取消隐藏。
```

线程 token 泄露或丢失时，主线程可以隐藏该线程，再用项目 token 开一个新线程。

## 已知限制

- `/authorize` 自动批准（没有登录页），安全性依赖 client secret 与 PKCE；请妥善保管 client secret。
- 线程 token 无法单独轮换（丢失时隐藏旧线程、重新 open_thread）。

## 许可证

AGPL-3.0，见 [LICENSE](LICENSE)。
