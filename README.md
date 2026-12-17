# AgentBot

**Open-source AI agents, on your terms.**

[Website](https://agentbot.chat) · [Português (Brasil)](README.pt-BR.md) · [Standalone Guide](docs/agentbot-standalone.md) · [Roadmap](ROADMAP.md) · [Contributing](CONTRIBUTING.md)

AgentBot is an open-source platform for building, running, and interacting with AI agents in environments you control. It is the open-source evolution of Ciatto Bot, whose development began on September 30, 2026.

## Product boundary

AgentBot is the Universal AI Agent Platform: agent creation, execution, planning, orchestration and supervision. [Plugável](https://plugavel.com) is the independent Universal AI Infrastructure, an optional provider of models, tools, context and governed connectivity. Neither product requires the other. See the mandatory [product boundary](docs/PRODUCT-BOUNDARY.md).

## Stack

- **Backend, CLI & Runner (`cmd/`, `internal/`):** Go 1.27+ (single static binary in production, PostgreSQL storage, WASI Python sandbox via wazero).
- **Web Interface (`web/`):** React 19, TypeScript, Vite 8, and Bun (precompressed static assets served directly by the Go server).

## Quick start

### Requirements

- Go `1.27.4+`
- [Bun](https://bun.sh) `1.4+`
- PostgreSQL

### Build

```bash
# Build frontend assets
cd web && bun install --frozen-lockfile && bun run build && cd ..

# Build backend, CLI, and runner
go build -o bin/agentbot ./cmd/bot
go build -o bin/agentbot-cli ./cmd/ciatto-cli
go build -o bin/agentbot-runner ./cmd/ciatto-runner
```

### Configure & run

Copy `.env.example`, configure your `DATABASE_URL` and a 32-byte base64 `CIATTO_BOT_ENCRYPTION_KEY`, inspect or initialize a local schema, and validate your configuration before startup:

```bash
./bin/agentbot --print-schema
./bin/agentbot --check-config
./scripts/run-local.sh
```

See [docs/agentbot-standalone.md](docs/agentbot-standalone.md) for local mode, clean database initialization (`--init-empty-local-db`), optional AI gateway/OIDC setup, and Plugável MCP integration.

## Docker

```bash
docker build -t openagentbot .
```

## Open source

Licensed under the [Apache License 2.0](LICENSE). Optional external services (such as Plugável) may have separate terms, availability, and pricing. Third-party components retain their applicable licenses and notices.

See the [roadmap](ROADMAP.md), [contribution guide](CONTRIBUTING.md), and [security policy](SECURITY.md).

Developed by [CIATTO](https://github.com/ciatto).
