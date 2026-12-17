# AgentBot

**Agentes de IA de código aberto, sob seu controle.**

[Site](https://agentbot.chat) · [English](README.md) · [Guia Standalone](docs/agentbot-standalone.md) · [Roadmap](ROADMAP.md)

AgentBot é uma plataforma open-source para criar, executar e interagir com agentes de inteligência artificial em ambientes controlados pelo usuário. É a evolução open-source do Ciatto Bot, cujo desenvolvimento começou em 30 de setembro de 2026.

## Fronteira de produto

AgentBot é a plataforma universal de agentes: criação, execução, planejamento, orquestração e supervisão. [Plugável](https://plugavel.com) é a infraestrutura universal de IA independente, fornecedora opcional de modelos, ferramentas, contexto e conectividade governada. Nenhum dos produtos depende obrigatoriamente do outro. Consulte a [decisão arquitetural obrigatória](docs/PRODUCT-BOUNDARY.md).

## Stack

- **Backend, CLI e Runner (`cmd/`, `internal/`):** Go 1.27+ (binário estático único em produção, PostgreSQL e sandbox Python WASI via wazero).
- **Interface Web (`web/`):** React 19, TypeScript, Vite 8 e Bun (assets estáticos pré-comprimidos servidos diretamente pelo servidor Go).

## Início rápido

### Requisitos

- Go `1.27.4+`
- [Bun](https://bun.sh) `1.4+`
- PostgreSQL

### Build

```bash
# Build do frontend
cd web && bun install --frozen-lockfile && bun run build && cd ..

# Build do servidor, CLI e runner
go build -o bin/agentbot ./cmd/bot
go build -o bin/agentbot-cli ./cmd/ciatto-cli
go build -o bin/agentbot-runner ./cmd/ciatto-runner
```

### Configuração e execução

Use `.env.example` como base, configure sua `DATABASE_URL` e uma chave `CIATTO_BOT_ENCRYPTION_KEY` (32 bytes em base64) e valide a configuração antes de iniciar:

```bash
./bin/agentbot --print-schema
./bin/agentbot --check-config
./scripts/run-local.sh
```

Consulte [docs/agentbot-standalone.md](docs/agentbot-standalone.md) para detalhes de modo local, inicialização limpa de banco (`--init-empty-local-db`), configuração opcional de gateway de IA/OIDC e integração com o Plugável.

## Docker

```bash
docker build -t openagentbot .
```

## Open source

Licenciado sob a [Apache License 2.0](LICENSE). Serviços externos opcionais podem possuir termos e preços próprios.

Desenvolvido pela [CIATTO](https://github.com/ciatto).
