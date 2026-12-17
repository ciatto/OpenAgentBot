# Product boundary — AgentBot and Plugável (owner decision, 2026-12-16)

**Accepted / permanent.** AgentBot is the **Universal AI Agent Platform**: create, configure, run, plan, coordinate and supervise agents that accomplish objectives. Plugável is the **Universal AI Infrastructure**: connect, provide and govern authorized resources for agents and applications. Plugável provides capabilities; AgentBot uses capabilities to achieve objectives. Neither requires the other. Integration is preferred, optional and provider-neutral; standalone operation must remain supported without a Plugável account, endpoint, credential or runtime.

| Capability | Plugável | AgentBot |
|---|---|---|
| AI model gateway, provider-account connectivity, MCP gateway | Infrastructure owner | Optional consumer; preserve direct/local provider and MCP adapters |
| Shared Context Engine, Dreaming, portable skills registry, shared Browser Use and Connect | Infrastructure owner | Consumer; preserve standalone/local equivalents needed for agent execution |
| Connected agent identity, sessions, capability discovery, permissions, quotas, usage and revocation | Infrastructure owner | Registered participant / consumer |
| ACP / A2A | Interoperability gateway, protocol transport and authorization | ACP Client and Agent; A2A participant |
| Agent Workspace messaging, discovery, receipts and shared context | Infrastructure transport and collaboration state | Participant; decides and executes tasks |
| Agent builder, prompts/personality, executable agent catalog | Not an infrastructure feature | Owner |
| Task planning, objective orchestration, workflows, executing teams, autonomous schedules | No autonomous agent runtime | Owner |
| Agent execution, sandbox, task checkpoints, recovery, human supervision, conversational UI | Infrastructure telemetry and bounded request handling only | Owner |
| Marketplace | Connections and tools | Executable agents, skills/templates and workflows |
| Technical API playground | Owner | Optional client functionality, not a gateway product |

Inference request routing (fallback, bounded tool calls and inference request lifecycle) and authorized tool/task transport are not autonomous objective orchestration. The latter belongs to AgentBot or an external agent. AgentBot owns execution state, task planning, retries/checkpoints and supervision; it must not duplicate a universal model/MCP/agent infrastructure gateway. Local memory, skills, direct providers, tools and sandbox/browser execution necessary for independent operation are permitted; do not turn these into a competing shared gateway. Corporate identity, data, billing and operations remain shared services where configured; local/self-hosted operation does not require them.

## Mandatory development and review gate

Before implementing or reviewing any feature, every agent and contributor MUST classify the capability, owner, execution vs infrastructure boundary, existing implementation to reuse, affected contracts, standalone compatibility and acceptance evidence. Add these fields to the task/PR/handoff. If out of scope, redirect to the correct product; do not implement a duplicate. If ambiguous, preserve current behavior and record the conflict for explicit owner decision. Reject out-of-bound changes in review; older roadmaps, examples, agent prompts and historical code do not override this decision. Only a subsequent explicit owner decision may change the boundary. No new third Agent Gateway product.

## Migration and commercial position

Preserve existing users, integrations, data, APIs and rollback; no deletion, rebranding or release is implied. Inventory existing overlapping code and move only with demonstrated parity and authorization. AgentBot is open-source/open-core agent execution (self-hosted plus optional managed hosting, automation, execution and Enterprise offerings); Plugável monetizes connectivity, governed resource usage and integrations. These are product boundaries, not claims of implemented functionality or commercial availability.
