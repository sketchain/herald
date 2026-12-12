# Herald（改造中）

本仓库 fork 自 [btouchard/herald](https://github.com/btouchard/herald)，正在改造为「多 agent 工作状态登记服务」：
各个 agent 线程通过 MCP 登记、更新自己在某个项目里的待办和进度，主线程（claude.ai 通过 Custom Connector 连入）统览全局。

当前阶段：已移除原有「从 Claude Chat 远程执行 Claude Code」的全部功能（executor、git、ngrok tunnel、MCP 推送通知、
基于本地路径的项目配置，以及 10 个旧 MCP 工具）。保留的骨架：

- 单二进制 Go 服务，SQLite（modernc.org/sqlite，零 CGO）
- `/mcp` 端点（mcp-go，Streamable HTTP）
- OAuth 2.1 + PKCE（供 claude.ai Custom Connector 使用）
- 配置加载、Dockerfile / docker-compose

新的数据模型、权限与工具将在后续变更中加入。

## 构建与测试

```bash
make build   # CGO_ENABLED=0
make test
make lint
```

## 许可证

AGPL-3.0，见 [LICENSE](LICENSE)。
