# Security Policy

## Reporting a Vulnerability

If you discover a security vulnerability in Litmus, please report it responsibly.

Please use GitHub private vulnerability reporting: <https://github.com/sketchain/litmus/security/advisories/new>. Do not open a public issue.

Please include:
- Description of the vulnerability
- Steps to reproduce
- Potential impact
- Suggested fix (if any)

## Response Timeline

- **Acknowledgment:** within 48 hours
- **Initial assessment:** within 1 week
- **Fix and disclosure:** coordinated with reporter

## Scope

- Litmus server (Go binary)
- OAuth 2.1 implementation
- MCP protocol handling
- SQLite storage
- Configuration parsing

## Out of Scope

- Claude Code CLI vulnerabilities (report to Anthropic)
- Infrastructure misconfigurations
- Social engineering

## Supported Versions

| Version | Supported |
|---|---|
| Latest release | ✅ |
| Previous release | Security fixes only |
| Older | ❌ |
