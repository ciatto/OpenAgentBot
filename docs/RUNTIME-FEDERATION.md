# AgentBot — autonomous runtime federation

Status: owner direction accepted 2026-12-16; implementation pending. Tracking: [#6](https://github.com/ciatto/OpenAgentBot/issues/6).
This is an execution architecture decision under [PRODUCT-BOUNDARY.md](PRODUCT-BOUNDARY.md), not a claim of shipped features.

## Product invariant
Every full AgentBot installation (desktop, laptop, server or managed cloud) can execute complete agents locally, independently of the central dashboard and other installations. A unified authorized workspace can discover, supervise and dispatch to multiple independent installations without relocating their execution. The user may choose a node; automatic placement is a later enhancement. Existing standalone mode and lightweight remote runners remain supported. Plugável provides optional model/MCP/tool infrastructure; AgentBot owns agent execution, orchestration and lifecycle. No mandatory Plugável account, shared gateway or new runtime engine.

## Evidence and reuse (main inspected 2026-12-16)
| Existing code | Observed behavior / next step |
| --- | --- |
| [runtime_v3.go](../cmd/bot/runtime_v3.go#L30) | executeTaskV3 opens DB sessions, resolves workspaces/context and creates MCP bridge; reuse this full lifecycle per installation, not just a model turn. |
| [runner main](../cmd/ciatto-runner/main.go#L457) | executeTurnJob invokes RunTurnWithFailover and streams results; retain the lightweight runner contract; do not confuse it with a full autonomous installation. |
| [runner_hub.go](../cmd/bot/runner_hub.go#L241) | Generic pending jobs indexed in memory by job ID, without explicit workspace/runner owner on the pending record. Recheck and repair ownership, persistence and replay semantics before scaling. |
| [pairing_api.go](../cmd/bot/pairing_api.go#L190) | runner and cross_server pairing, scoped API tokens and bot_host_servers registry; extend these contracts instead of inventing parallel enrollment. |

Line anchors are navigational and may drift. Re-read current source before every change; record exact SHA, symbols, tests and deployed evidence. Prioritize existing storage, leases, scheduler, APIs, frontend and identity. If missing, introduce the smallest compatible addition. Do not claim a feature exists based on names, docs or UI alone.

## Target topology
- Full installation: stable installation ID, full Runtime V3 and local durable state, schedules, workspace roots and local authorization. Local runtime must work without federation when its own dependencies are available.
- Control surface: workspace-scoped federated inventory, freshness/status, agent home installation and explicit execution target; command requests to owner, not direct writes to remote state.
- Lightweight runner: optional delegated tools/turns; preserve current behavior and backward compatibility.
- Federation transport: reuse pairing/host registry and existing authenticated transport when feasible. Outbound connections for NAT, least-privilege node credentials, explicit enrollment/revocation, TLS, capability/version negotiation. Do not reuse broad read/write scopes by default.
- State: owning installation is authoritative for its execution. Globally unambiguous IDs (installation + workspace + agent/run IDs), ordered durable events/outbox, cursor-based reconnect, deduplication and conflict policy. Sync only authorized metadata and selected state, not raw credentials, arbitrary files or private data. Offline status must distinguish stale information from failure.
- Scheduling: explicit placement first; later capability/availability-aware placement. Durable claims, leases, fencing tokens and idempotency keys. No automatic takeover without portable checkpoint and proven ownership handoff; ambiguous external effects require reconciliation, not blind retry. Offline nodes may continue local work but must not independently acquire the same federated execution.
- Security: enforce workspace/installation/run ownership on commands, job events and receipts; local filesystem policies, scoped tools, consent and audit. Revocation and version mismatch fail safely. No hidden remote access.

## Incremental roadmap
1. P0: inspect/fix generic runner job event ownership and cross-workspace isolation; preserve protocol; implement durable job delivery, claims, receipt deduplication and restart recovery using existing persistence and lease mechanisms where verified.
2. P1: certify complete standalone runtime on two distinct hosts; local execution, sessions, schedules, workspaces and tools; preserve existing deployment/install paths.
3. P1: extend cross-server enrollment and host registry; unified agent catalog and manual placement in existing UI; no competing gateway.
4. P1: command/status/event sync, offline operation and reconnect reconciliation.
5. P2: capability-aware scheduler, checkpoint portability, safe migration/failover where supported, and observability.
6. P2: optional managed cloud and enterprise fleet policies; validate independently of commercial plans.

## Release acceptance
- Two independent full installations, one desktop and one server, run agents concurrently with evidence of host-local runtime processes, state and tool execution.
- One authorized dashboard discovers both and can select the correct target; offline status and unsupported operations are accurate.
- Disconnect only federation connectivity: local execution and local schedules continue if dependencies are reachable; reconnect reconciles events without duplicated side effects.
- Restart each participant and verify durable recovery, ownership fencing, event ordering and idempotency; prove negative tests for foreign workspace/runner/job IDs, revoked enrollment and incompatible versions.
- Existing standalone installs and remote lightweight runner clients retain parity. Validate explicit local workdir mapping and filesystem scope.
- No new shared model/MCP infrastructure in AgentBot; provider-neutral direct adapters remain functional.
- Each PR links #6 and includes exact code evidence, scope, compatibility, rollback and test results. Follow AGENTS.md, no GitHub Actions for CIATTO work. Do not close implementation tracking when only documentation merges. No production deployment is implied by this decision.
