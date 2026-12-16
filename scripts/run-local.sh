#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

# Start the reviewed standalone binary; do not provision databases or download dependencies here.
if [[ -z "${DATABASE_URL:-}" && -z "${DATABASE_URL_FILE:-}" ]]; then
  printf '%s\n' 'Configure DATABASE_URL or DATABASE_URL_FILE for an operator-owned PostgreSQL instance.' >&2
  exit 1
fi
if [[ -z "${AGENTBOT_ENCRYPTION_KEY:-}" && -z "${AGENTBOT_ENCRYPTION_KEY_FILE:-}" && -z "${CIATTO_BOT_ENCRYPTION_KEY:-}" && -z "${CIATTO_BOT_ENCRYPTION_KEY_FILE:-}" ]]; then
  printf '%s\n' 'Configure a private 32-byte base64 encryption key before starting AgentBot.' >&2
  exit 1
fi
export PORT="${PORT:-127.0.0.1:3100}"
export ENVIRONMENT="${ENVIRONMENT:-development}"
export AGENTBOT_MODE=local
if [[ "${AUTO_MIGRATE:-false}" != "false" ]]; then
  printf '%s\n' 'Automatic runtime schema migration is disabled. Initialize a dedicated database separately.' >&2
  exit 1
fi
export AUTO_MIGRATE=false
export AGENTBOT_DATA_DIR="${AGENTBOT_DATA_DIR:-${CIATTO_BOT_DATA_DIR:-$HOME/.agentbot}}"
binary="${AGENTBOT_BINARY:-$AGENTBOT_DATA_DIR/bin/agentbot}"
if [[ ! -x "$binary" ]]; then
  printf '%s\n' 'AgentBot binary is missing. Build it explicitly before starting.' >&2
  exit 1
fi
exec "$binary"
