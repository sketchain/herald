# Litmus · 多 agent 工作状态登记服务

> 最早 fork 自 [btouchard/herald](https://github.com/btouchard/herald)，原来「从 Chat 远程执行 Claude Code」的功能已全部删除，现已改名为 Litmus（Go module `github.com/sketchain/litmus`）。

## 是什么

一个自托管的 MCP（Model Context Protocol）服务：**单个 Go 二进制 + SQLite**（modernc.org/sqlite，零 CGO），通过 Streamable HTTP 暴露一个 `/mcp` 端点。

- 各个 **agent 线程**（例如分散在不同终端 / 机器上的 Claude Code 会话）通过 MCP 登记、更新自己在某个项目里「当前在做什么、状态、待办」。
- **主线程**（claude.ai 经 Custom Connector、[Litmus-iOS](https://github.com/sketchain/Litmus-iOS) App，都走 OAuth 连入，各用一个 OAuth client）统览所有项目和线程，必要时修改。
- 每次写操作都会追加一条变更记录（谁、什么操作、改前 → 改后、时间），用于查历史。

数据模型：

| 对象 | 字段 |
|---|---|
| 项目 project | id、name（唯一）、description、goal / direction / decisions（markdown）、项目 token、创建时间、最近修改时间与来源 |
| 线程 thread | id、所属项目（必填）、name、current（一句话，整体替换）、status（`active` / `blocked` / `done`）、hidden、线程 token、创建时间、最近修改时间与来源 |
| 待办 todo | id、所属线程、text、state（`todo` / `doing` / `done`）、排序、更新时间 |
| 变更 event | 项目、线程、actor、action、before、after、时间 |

## 三种身份

三种身份共用同一个 `/mcp` 端点，按 `Authorization: Bearer <token>` 区分：

| 身份 | token | 能做什么 |
|---|---|---|
| 主线程 | OAuth 2.1 access token（claude.ai Custom Connector / Litmus-iOS 自动获取，按 OAuth client 区分来源） | 全部权限 |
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
| `update_project_info(project, name?, description?, goal?, direction?, decisions?)` | 传了的字段整体替换；name 必须唯一，重名返回 `conflict` |
| `project_overview(project?, include_hidden=false)` | 不传 project：所有项目的线程数、active/blocked/done 计数、待办完成比例、最近更新时间与来源；传了：该项目的项目层内容 + 每个线程一行（name / status / current / 待办 x/y / 更新时间 / 修改来源），`include_hidden=true` 时包含已隐藏线程 |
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

## 修改来源标注

每个项目、每个线程都记录**最近一次修改的来源和时间**（`updated_by` / `updated_at`），每条 event 也记录 actor：

| actor | 含义 | 文本里显示为 |
|---|---|---|
| `main:<client name>` | 主线程，经某个 OAuth client（如 `main:claude.ai`） | 主线程（claude.ai）/ main (claude.ai) |
| `main:iOS` | 仓库所有者本人在 Litmus-iOS 上手动操作 | **用户（iOS）/ user (iOS)** |
| `thread:<thread id>` | 线程 token | 线程 / thread thr_… |
| `project:<project name>` | 项目 token（open_thread） | 项目 token（name） |

- 最近一次修改来自 iOS 时，`project_overview`、`list_threads`、`get_thread`、`get_my_thread` 的文本里会明确提示 **「✏️ 用户在 iOS 上手动修改过 / edited by the user on iOS」**，让读到的 Claude 知道这是用户本人改的。
- 线程 token 调 `get_my_thread` 也能看到自己线程上的这条提示；它只涉及自己的线程，不会带出项目层内容或其他线程。
- 「iOS」是按 OAuth client 的 `name` 判断的（不区分大小写），所以 Litmus-iOS 用的 client 的 `name` 请写 `iOS`。
- 升级前已有的数据：迁移时按 event 日志回填来源，旧 event 的 actor 是 `main`（显示为「主线程 / main」）。

## 返回格式（structuredContent）

每个工具的返回同时包含两份：

- **文本**：给 Claude 读（emoji、列表），格式保持不变。
- **`structuredContent`**：给程序读的 JSON，每个工具都在 `tools/list` 里声明了对应的 `outputSchema`。[Litmus-iOS](https://github.com/sketchain/Litmus-iOS) 只读这一份。**字段是对外契约：只加不改不删。** 时间一律是 RFC 3339（UTC，精确到秒，如 `2026-12-12T08:30:00Z`）。

出错时 `isError: true`，文本为 `❌ [code] 中英双语说明`，`structuredContent` 为 `{code, message}`，code 是 `forbidden` / `not_found` / `invalid_argument` / `conflict`（服务端内部错误为 `internal`）。

| 工具 | structuredContent |
|---|---|
| `create_project` / `rotate_project_token` | `{project: Project, project_token}` |
| `update_project_info` | `{project: Project}` |
| `project_overview` | 不传 project：`{scope: "all", projects: [ProjectSummary]}`；传了：`{scope: "project", project: ProjectDetail}` |
| `list_threads` | `{threads: [Thread]}` |
| `get_thread` / `get_my_thread` | `{thread: ThreadDetail}`（`get_my_thread` 的 `events` 为空数组） |
| `rename_thread` / `hide_thread` / `unhide_thread` / `set_current` / `set_status` / `hide_self` | `{thread: Thread}`（修改后） |
| `open_thread` | `{thread: Thread, thread_token, mcp_url}` |
| `add_todo` / `update_todo` / `remove_todo` | `{todo: Todo, thread: Thread}`（修改后的待办，删除时为被删的待办；以及修改后的线程） |

对象字段（「来源」= `updated_at`、`updated_by`、`updated_by_user`，最后一个在来源是 `main:iOS` 时为 true）：

| 对象 | 字段 |
|---|---|
| Project | `id`、`name`、`description`、`goal`、`direction`、`decisions`、`created_at`、来源 |
| ProjectSummary | `id`、`name`、`description`、`thread_counts{visible, active, blocked, done, hidden}`、`todos_done`、`todos_total`、`created_at`、来源（项目自身字段的最近修改）、`last_updated_at` / `last_updated_by` / `last_updated_by_user`（项目及其所有线程中最近的一次修改） |
| ProjectDetail | ProjectSummary 全部字段 + `goal`、`direction`、`decisions`、`include_hidden`、`threads: [Thread]` |
| Thread | `id`、`project_id`、`project_name`、`name`、`current`、`status`、`hidden`、`todos_done`、`todos_total`、`created_at`、来源 |
| ThreadDetail | Thread 全部字段 + `todos: [Todo]` + `events: [Event]`（最新在前，最多 20 条） |
| Todo | `id`、`thread_id`、`text`、`state`、`position`、`created_at`、`updated_at` |
| Event | `id`、`project_id`、`thread_id`、`actor`、`actor_is_user`、`action`、`before`、`after`、`created_at` |

`thread_counts` 里 active / blocked / done 只统计未隐藏线程，`todos_done` / `todos_total` 也只统计未隐藏线程。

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
| `LITMUS_TRUSTED_PROXIES` | `server.trusted_proxies`，逗号分隔，替换整个列表（默认 `127.0.0.1/32,::1/128`；设为空字符串表示不信任任何代理） |
| `LITMUS_CLIENT_SECRET_<ID>` | 某个 OAuth client 的 secret（见下方「OAuth client」） |

secret 只能放在环境变量或 secret 文件里，不要写进 YAML。

`server.host` 默认只监听本机。监听非回环地址（如 `0.0.0.0`）是允许的，启动时会打一条 warn 日志——请确保外部只能经由 TLS 反向代理访问。

子路径部署的最小配置（例：`https://mcp.icmp.day/status/`）：

```yaml
server:
  host: "127.0.0.1"
  port: 8420
  public_url: "https://mcp.icmp.day/status"   # 带路径前缀，结尾不要 /
auth:
  clients:
    - id: "litmus-claude-ai"
      name: "claude.ai"
      redirect_uris:
        - "https://claude.ai/oauth/callback"
        - "https://claude.ai/api/oauth/callback"
        - "https://claude.ai/api/mcp/auth_callback"
    - id: "litmus-ios"
      name: "iOS"
      redirect_uris:
        - "litmus://oauth/callback"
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

### OAuth client

`auth.clients` 是一个列表，每项是一个能以主线程身份接入的 OAuth client：

| 字段 | 说明 |
|---|---|
| `id` | OAuth client_id，只能包含字母、数字、`.`、`_`、`-`，不能重复 |
| `name` | 显示名，变更历史里记为 `main:<name>`；不能重复（不区分大小写）。Litmus-iOS 用的 client 请写 `iOS` |
| `redirect_uris` | 允许的回调地址，精确匹配 |

不配 `auth.clients` 时默认就是上面这两个 client（`litmus-claude-ai` 和 `litmus-ios`）。

**每个 client 各自一份 secret**，不能写在 YAML 里，来源按优先级：

1. 环境变量 `LITMUS_CLIENT_SECRET_<ID>`：client id 转大写，字母数字以外的字符换成 `_`。例：`litmus-claude-ai` → `LITMUS_CLIENT_SECRET_LITMUS_CLAUDE_AI`，`litmus-ios` → `LITMUS_CLIENT_SECRET_LITMUS_IOS`。
2. 配置目录（`--config` 所在目录，默认 `~/.config/litmus/`，Docker 里是 `/config`）下的 `secret.<client id>` 文件，例如 `secret.litmus-ios`。不存在时首次启动自动生成（256 位随机数，权限 0600）。

启动横幅会打印每个 client 的 Client ID、Client Secret 和回调地址。

授权码、access token、refresh token 都绑定发放它的 client：换 token、刷新时校验 client 一致，一个 client 的 token 不能被另一个 client 使用。JWT 用各 client 自己的 secret 派生的密钥签名，所以**轮换某个 client 的 secret 只会让这个 client 的会话失效**：

```bash
litmus rotate-secret --client litmus-ios   # 只轮换 iOS
litmus rotate-secret                       # 轮换全部 client
```

轮换后重启服务，并在对应客户端里填新 secret 重新登录（设了 `LITMUS_CLIENT_SECRET_<ID>` 环境变量的 client，以环境变量为准）。从 `auth.clients` 里删掉某个 client，它发出的 token 也随即失效。

### 反向代理

**受信任代理与客户端 IP**：`/authorize`、`/token` 按客户端 IP 限流（`rate_limit.oauth_requests_per_minute`，默认每分钟 10 次、突发 `oauth_burst` 5 次）。客户端 IP 这样确定：

- 直接连进来的地址（RemoteAddr）**不在** `server.trusted_proxies` 里：就用这个地址，`X-Forwarded-For` 完全忽略。客户端自己带上伪造的 `X-Forwarded-For` 没有任何作用。
- 直接连进来的地址**在** `server.trusted_proxies` 里：读 `X-Forwarded-For`，从右往左跳过属于受信任代理的地址，第一个不受信任的就是客户端（解析不了的条目也当作不受信任）；如果全都受信任，取最左边那个。不支持 `X-Real-IP`。

`trusted_proxies` 是 IP 或 CIDR 列表，默认 `["127.0.0.1/32", "::1/128"]`，即反代和 Litmus 在同一台机器上直接运行的情况。多级代理（例如 CDN → 反代 → Litmus）时，把每一级都加进去。只加你自己控制的代理：列表里的地址可以替任何人声明来源 IP。

反代必须把客户端地址**追加**到 `X-Forwarded-For`：

- **Caddy**：`reverse_proxy` 默认就会带上 `X-Forwarded-For`，不用额外配置。
- **nginx**：需要写 `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`（下面的示例里已经有）。不写的话 Litmus 只能看到 nginx 自己的地址，所有用户共用同一份限流额度。

**路由**：除了 `/status/` 本身，**建议把根路径下带 `/status` 后缀的三个 `.well-known` 地址也转发过来**：RFC 8414 / RFC 9728 规定的发现地址是在域名根部插入 `.well-known`，客户端会优先请求这些地址。它们带了 `/status` 后缀，不会和同域名下的其他服务冲突。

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
litmus rotate-secret [--client <id>]  # 轮换 OAuth client secret（需重启，对应客户端需重新连接）
litmus version        # 版本号、commit、构建时间
```

裸机部署推荐以 systemd 用户服务直接运行二进制（默认监听 `127.0.0.1`）。

### Docker

镜像内通过环境变量 `LITMUS_HOST=0.0.0.0` 在容器内监听所有地址（否则端口映射进不来），数据库默认在 `/data/litmus.db`，配置目录为 `/config`（`litmus.yaml` 可选，各 OAuth client 的 secret（`secret.<client id>`）自动生成在这里，所以要可写）。

**端口映射请绑到宿主机的 `127.0.0.1`**，再由宿主机上的反向代理对外暴露并终止 TLS：

```yaml
# docker-compose.yml
services:
  litmus:
    image: sketchill/litmus:latest
    ports:
      - "127.0.0.1:8420:8420"
    volumes:
      - ./config:/config     # litmus.yaml + 自动生成的 secret.<client id>（需可写）
      - ./data:/data         # SQLite 数据库
    environment:
      - LITMUS_LOG_LEVEL=info
      # - LITMUS_PUBLIC_URL=https://mcp.icmp.day/status
      # 宿主机上的反代经端口映射进来，容器看到的对端是下面网络的网关
      - LITMUS_TRUSTED_PROXIES=127.0.0.1/32,::1/128,172.31.240.1
    restart: unless-stopped

networks:
  default:
    ipam:
      config:
        - subnet: 172.31.240.0/24    # 固定网段，让网关地址可预期；冲突时自行换一个
          gateway: 172.31.240.1
```

**容器里的受信任代理**：反代经 Docker 网桥连进容器时，Litmus 看到的 RemoteAddr 不是 `127.0.0.1`，而是网桥的网关地址：

- **反代跑在宿主机上**（Caddy / nginx 访问 `127.0.0.1:8420`）：请求经端口映射进入容器，对端是该 compose 网络的网关。上面的示例给网络固定了网段 `172.31.240.0/24`，所以信任网关 `172.31.240.1`。不固定网段时，可以用 `docker network inspect <项目名>_default` 查网关地址（默认网桥 `docker0` 一般是 `172.17.0.1`）。
- **反代也是容器**，并且和 Litmus 在同一个 compose 网络里：对端是反代容器自己的地址。给它分配固定 IP（`networks.default.ipv4_address`）并信任这个 IP；不要信任整个网段，否则同网络里的其他容器也能伪造来源。

不配置的话不会出安全问题，只是所有请求都按网关地址计数，大家共用同一份 OAuth 限流额度。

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

1. 启动服务，启动横幅会打印 **MCP URL** 以及每个 client 的 **Client ID**、**Client Secret**（secret 也保存在配置目录下的 `secret.litmus-claude-ai` 文件中）。
2. claude.ai → Settings → Connectors → **Add custom connector**：
   - Name：随意（例如「工作状态」）
   - URL：`https://mcp.icmp.day/status/mcp`（MCP 端点，带 `/mcp`）
   - 展开 **Advanced settings**，填 OAuth Client ID `litmus-claude-ai` 和它的 Client Secret。
3. 点 Connect，完成 OAuth 授权（服务端自动批准，安全性依赖 client secret + PKCE）。
4. 在对话里启用该 connector，例如：「用 project_overview 看一下所有项目」「新建项目 foo 并把项目 token 给我」。

## 在 Litmus-iOS 登录（主线程）

[Litmus-iOS](https://github.com/sketchain/Litmus-iOS) 的登录页填：

- 服务器地址：服务端的 `public_url`，例如 `https://mcp.icmp.day/status`（**不带** `/mcp`，可以带子路径）
- Client ID：`litmus-ios`
- Client Secret：启动横幅里 `iOS` client 的 secret（或配置目录下 `secret.litmus-ios` 的内容）

App 通过 `.well-known` 发现授权端点，用 PKCE 走 `/authorize`，回调 `litmus://oauth/callback`（必须在 `iOS` client 的 `redirect_uris` 里）。App 里做的每次修改都记为 `main:iOS`，Claude 会看到「✏️ 用户在 iOS 上手动修改过」。

## 从旧配置迁移

以前的单 client 配置（`auth.client_id` / `auth.client_secret` / `auth.redirect_uris`）不再支持，启动时会报错提示改用 `auth.clients`：

1. 把 `auth` 段改成上面的 `clients` 列表（或直接删掉 `auth` 段，使用默认的两个 client）。
2. 旧的 `secret` 文件不再使用，可以删除；新 secret 首次启动时生成在 `secret.<client id>`。原来用 `HERALD_CLIENT_SECRET` / `LITMUS_CLIENT_SECRET` 环境变量的，改成 `LITMUS_CLIENT_SECRET_LITMUS_CLAUDE_AI`。
3. 原有的 OAuth 会话全部失效：在 claude.ai 删除旧 connector，按上文用 `litmus-claude-ai` 和新 secret 重新添加。项目 / 线程 token 不受影响。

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

- `/authorize` 自动批准（没有登录页），安全性依赖 client secret 与 PKCE；请妥善保管各 client 的 secret。
- 「用户在 iOS 上手动修改过」的判断依据是 client 名为 `iOS`，任何拿到 iOS client secret 的人都会被标注为用户本人。
- 线程 token 无法单独轮换（丢失时隐藏旧线程、重新 open_thread）。

## 许可证

AGPL-3.0，见 [LICENSE](LICENSE)。
