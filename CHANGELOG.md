# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Multiple OAuth clients: `auth.clients` (id, name, redirect_uris), each with its own secret from `LITMUS_CLIENT_SECRET_<ID>` or the auto-generated `secret.<client id>` file; defaults to `litmus-claude-ai` (claude.ai) and `litmus-ios` (iOS, `litmus://oauth/callback`). Authorization codes, access and refresh tokens are bound to the issuing client and JWTs are signed with a per-client key; `litmus rotate-secret --client <id>` rotates one client
- Change source: the main thread identity carries its OAuth client; events record `main:<client name>`; projects and threads record their latest modifier (`updated_by`, SQLite migration 3, backfilled from events). Text output shows the source everywhere and flags changes made on iOS with "✏️ 用户在 iOS 上手动修改过 / edited by the user on iOS" (also visible to a thread token on its own thread)
- `update_project_info` accepts `name` (unique, `conflict` otherwise) and `description`; `project_overview` accepts `include_hidden`
- Every tool returns `structuredContent` with a declared `outputSchema` (RFC 3339 times); errors carry `{code, message}` with `isError`
- `server.trusted_proxies` (IPs / CIDRs, default `127.0.0.1/32`, `::1/128`; env `LITMUS_TRUSTED_PROXIES`) and `rate_limit.oauth_requests_per_minute` / `rate_limit.oauth_burst` (default 10 / 5, previously hard-coded)

### Security

- The per-IP rate limit on `/authorize` and `/token` no longer trusts `X-Forwarded-For` unconditionally (a forged header bypassed it). The header is only read when the peer is a trusted proxy, and the client is the rightmost untrusted hop

### Changed

- Renamed the project from Herald to **Litmus**, without backward compatibility: Go module `github.com/sketchain/litmus`, binary and command `litmus` (`cmd/litmus`), environment variable prefix `LITMUS_`, default config `~/.config/litmus/litmus.yaml` (search path `/etc/litmus/litmus.yaml` < `~/.config/litmus/litmus.yaml` < `./litmus.yaml` < `$LITMUS_CONFIG`), example `configs/litmus.example.yaml`, default database `litmus.db`, default OAuth client ID `litmus-claude-ai`
- `server.host` may now be a non-loopback address (e.g. `0.0.0.0`); the default stays `127.0.0.1` and a warning is logged when listening on a non-loopback address
- Docker image listens on `0.0.0.0` inside the container (`LITMUS_HOST`), stores the database in `/data` and the config / client secret in `/config`; the compose example publishes `127.0.0.1:8420:8420` and mounts both directories
- CI runs on pushes and pull requests to `dev` and `main`; golangci-lint bumped to v2.16.0 (built with Go 1.26)
- Releases: every push to `main` bumps the patch number on top of `VERSION` (`0.1` → `v0.1.0`, `v0.1.1`, …), tags, publishes a GitHub Release with goreleaser and pushes multi-arch (`linux/amd64`, `linux/arm64`) images `sketchill/litmus:<version>` and `:latest`, all in one workflow (replaces the tag-triggered release workflow)

### Added

- Environment overrides `LITMUS_HOST`, `LITMUS_PORT`, `LITMUS_PUBLIC_URL`, `LITMUS_LOG_LEVEL`, `LITMUS_DB_PATH`
- `litmus version` prints the injected version, commit and build time

- Multi-agent status registry: projects (goal / direction / decisions), threads (current, status, hidden), ordered todos and an append-only event log (SQLite migration 2)
- Three identities on `/mcp`, selected by Bearer token: main thread (OAuth), project token (`pt_…`, `open_thread` only), thread token (`tt_…`, own thread only); tokens are 32-byte random values stored as SHA-256 hashes and shown once
- 17 MCP tools with bilingual (English / Chinese) descriptions; `tools/list` is filtered per identity and forbidden calls return explicit `forbidden` errors
- Hidden threads are reclaimed automatically on the next tool call made with their own token
- Path-prefix deployment: when `server.public_url` has a path, `/mcp`, OAuth endpoints and RFC 9728 / RFC 8414 metadata (prefixed and path-inserted) carry the prefix, with or without prefix stripping by the proxy; OpenID discovery fallback
- `client_secret_basic` accepted at the token endpoint
- `server.public_url` validation

### Fixed

- SQLite pragmas (WAL, busy timeout, foreign keys) now use modernc.org/sqlite `_pragma` syntax and actually apply

### Removed

- Single-client OAuth configuration (`auth.client_id`, `auth.client_secret`, `auth.redirect_uris`), the `secret` file and `HERALD_CLIENT_SECRET`; the old keys now fail with a migration hint
- Remote Claude Code execution stack: `internal/executor` (incl. `claude`), `internal/git`, `internal/tunnel` (ngrok), `internal/notify`, `internal/project`, `internal/task`
- All legacy MCP tools: `list_projects`, `start_task`, `check_task`, `get_result`, `list_tasks`, `cancel_task`, `get_diff`, `read_file`, `herald_push`, `get_logs`
- `execution`, `projects`, `notifications` and `tunnel` configuration sections; `HERALD_NGROK_AUTHTOKEN`
- Legacy `tasks` / `task_events` tables (dropped on startup, no data migration); schema tracking moved to `schema_migrations`
- Remote download / ngrok / project steps from `install.sh` (local install only)
- MkDocs site, French README and MCP registry manifest describing the legacy product
- Unused `database.retention_days` option

<!-- Versions below are upstream btouchard/herald releases, kept for history. -->

## [0.1.1] — 2026-02-14

### Added

- Optional ngrok tunnel integration (`tunnel.enabled` in config) for instant HTTPS exposure without reverse proxy setup
- Dual-serve architecture: Herald serves both local (`127.0.0.1`) and tunnel (ngrok) listeners with the same router
- Environment variable `HERALD_NGROK_AUTHTOKEN` for secure token management
- Interactive setup wizard in install script (port, exposure method, project configuration)
- `--local` flag for install script to install from local `bin/` directory
- Config backup with timestamp when setup wizard overwrites an existing config

### Fixed

- Graceful shutdown: SSE connections no longer block server shutdown for 10+ seconds
- OAuth redirect URI: added `https://claude.ai/api/mcp/auth_callback` to default allowed redirect URIs
- Startup banner now displays the full MCP URL (e.g. `https://xxx.ngrok-free.app/mcp`)
- Tunnel error messages: common ngrok errors now show actionable remediation steps
- Executor pipe draining: fixed race condition where stdout/stderr pipes were not fully drained before `Wait()`

### Removed

- Dashboard references (moved to long-term roadmap)

## [0.1.0] — 2026-02-12

### Added

- MCP server with Streamable HTTP transport
- 10 MCP tools: `start_task`, `check_task`, `get_result`, `list_tasks`, `cancel_task`, `get_diff`, `list_projects`, `read_file`, `herald_push`, `get_logs`
- Async task execution with Claude Code CLI
- OAuth 2.1 + PKCE authentication with auto-generated secrets
- `herald rotate-secret` and `herald health` subcommands
- Git branch isolation per task
- Session resumption (multi-turn Claude Code conversations)
- `herald_push` — bidirectional bridge allowing Claude Code to push session context for remote continuation
- Linked task type for sessions pushed via `herald_push`
- Configurable model per task (`model` parameter on `start_task`)
- Long-polling on `check_task` (returns on status change)
- Multi-project support with per-project allowed tools
- SQLite persistence (pure Go, zero CGO)
- MCP push notifications (server-initiated, via SSE)
- Per-token and per-IP rate limiting (token bucket algorithm)
- `docker-compose.yml` for minimal deployment
- Structured logging with `log/slog`
- README in English and French

### Security

- Validate `redirect_uri` against configured allowlist (prevents open redirect)
- Enforce mandatory PKCE S256 on all OAuth flows
- Enforce `max_concurrent` task limit
- Validate and clamp `timeout_minutes` against `max_timeout`
- Constant-time secret comparison with SHA-256 hashing at rest
