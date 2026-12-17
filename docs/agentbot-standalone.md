# AgentBot standalone installation (development candidate)

This document describes the proposed standalone configuration. It is not evidence of a completed or certified release.

## Product boundary

[AgentBot's permanent product boundary](PRODUCT-BOUNDARY.md) requires standalone execution to remain independent of Plugável. Optional integrations must use authorized adapters and must not require a Plugável account for local operation. Local execution capabilities remain supported subject to their configuration; no new universal infrastructure gateway is implemented here.

## Requirements

- Go as declared in go.mod, Bun for the web build, and an operator-owned PostgreSQL database.
- A private, persistent base64-encoded 32-byte encryption key. Do not reuse a key or a database from another product.
- A database initialized using the reviewed AgentBot schema. Use a dedicated migration identity and a runtime identity with only necessary data permissions.
- Reviewed source and dependencies. Build the web assets and application explicitly; no installer downloads or starts a database automatically.

## Local mode

Configure the variables in .env.example through your service manager or shell. Do not commit values. DATABASE_URL and AGENTBOT_ENCRYPTION_KEY accept a private *_FILE instead of a direct value, not both. AGENTBOT_CLIENT_SECRET, AGENTBOT_AI_CLIENT_SECRET and AGENTBOT_METRICS_TOKEN are the canonical product-specific secret names; their previous CIATTO_BOT_ equivalents remain compatible, but do not configure both names for the same setting. On Unix, file permissions must prohibit group and other access. This file reader deliberately rejects symbolic links.

The default listener is 127.0.0.1:3100 and the default data directory is ~/.agentbot. Existing CIATTO Bot data is not migrated automatically. Local and hybrid modes require a loopback IP listener; the local operator sign-in is intended only for direct loopback requests. Do not expose it through a reverse proxy, tunnel, container port forwarding, or another network service. Local mode is not multi-user authentication.

Build the executable separately, then use scripts/run-local.sh with the reviewed binary (AGENTBOT_BINARY can specify its path). Normal server startup rejects AUTO_MIGRATE values other than false. Initialize a dedicated local database explicitly; production schema changes require separately reviewed tooling.

## Optional AI integration

No gateway URL, issuer, audience or shared client ID is supplied by default. To configure a compatible service, provide the URL and its own service-client credentials through the documented CIATTO_AI_* and CIATTO_BOT_AI_* variables and the explicitly configured issuer. These legacy variable names remain temporarily compatible; they do not imply a mandatory CIATTO account. Human OIDC credentials are separate. Plugável is the preferred planned integration; its live interoperability is not certified yet. Embeddings require independent authorization. Never reuse a human session token as a service credential.

Only production cloud mode permits a non-loopback listener. Cloud mode requires explicit confidential OIDC configuration and is not a passwordless network version of local mode. Cloud deployment, full dependency resolution, schema migration and application end-to-end validation remain release gates.

## CLI and runner

Set CIATTO_BOT_API_URL explicitly to your installation origin before using the CLI. It no longer defaults to the legacy hosted service. Use HTTPS or loopback HTTP; do not supply credentials in the URL. The runner likewise requires an explicit origin, uses ~/.agentbot for new local data by default, and rejects HTTP redirects. Existing local data is not migrated automatically.

For cloud plugin OAuth, configure the installation's HTTPS /api/auth/callback URL explicitly. Invalid or absent configuration disables the plugin client metadata, OAuth start, and callback. Local OAuth continues to require its own registered loopback client. AI generation, streaming, capabilities and asset requests do not follow redirects: configure the actual gateway endpoint rather than a redirecting URL.

### Service identity and embedding indexes

AGENTBOT_AI_ISSUER optionally selects a different issuer for service credentials than human OIDC. If absent, the explicitly configured CIATTO_CORE_ISSUER remains compatible. No implicit remote service is selected.

Embeddings are disabled unless CIATTO_BOT_KNOWLEDGE_EMBEDDING_MODEL and AGENTBOT_EMBEDDING_REVISION are both set, the gateway is valid, and service credentials are configured. The gateway must implement the existing /v1/embeddings contract, including input_type and the data envelope. This is not a claim of universal OpenAI API compatibility. Embeddings use a separately scoped service token.

Stored neural vectors are namespaced by gateway, service issuer, audience, client ID, model and revision. Rotate the revision when the provider changes the underlying embedding model. Old unqualified vectors are not automatically reused. Reindex explicitly on an operator-owned database to use the new namespace; this replaces that document's previous neural chunks under the existing revision and authorization checks. Back up existing data before migration. Local lexical retrieval remains independent. No database migration or reindex is automatically performed by this change.

### Optional Plugável integration

Plugável remains a preferred, optional integration through the canonical gateway https://ops.ciatto.app/mcp. Do not substitute another host for that trusted gateway: specialized capability discovery and receipt handling rely on its identity. Other MCP servers use the ordinary plugin configuration and permission model. No connection is established merely by installing AgentBot.

The browser accepts Plugável OAuth authorization only with a recognized gateway, unambiguous critical PKCE parameters and a callback matching the current installation origin. Configure an official client and exact callback for the installation; deployments using a different console origin require separate compatibility review. Stored connection metadata is not proof of live authorization. Live interoperability remains unverified.

### Commercial boundaries

The standalone distribution does not implement AgentBot subscription checkout, credit top-up, managed-server provisioning or marketplace payouts. Former simulated commercial endpoints are unavailable; the retired payouts path returns 404 rather than resolving to a marketplace listing. The self-hosted panel does not advertise those operations or fabricate account balances. Agent orchestration, provider configuration, knowledge retrieval, runners and governance remain available subject to their own configuration and permissions. External services may charge under their own contracts. Legacy schema tables are retained for compatibility; no commercial rows or existing operator data are deleted by this change.

The marketplace in this edition supports free, published listings only. Paid and unpublished legacy listings are excluded from catalog, detail, installation, updates and deep-link resolution; their records are retained without conversion. New nonzero prices are rejected before database access. No purchase or payment entitlement is created.

Marketplace packages that include MCP connections or request tool permissions require manual setup in the normal Integrations flow. Installation and update cannot change existing plugin destinations, reuse stored credentials, grant tools, or opt into automatic updates. New template agents are paused and supervised. Imported skills are disabled community content; review and enable them explicitly. Installation is insert-only and transactional, including agent, skills, audit, revision and installation record. Existing names cause a conflict rather than overwrite. Package updates, including forced overwrite, remain unavailable until a reviewed transactional update flow is delivered. No existing data is changed by this policy.

## Clean local schema preparation

The candidate binary accepts --print-schema without reading credentials or opening a connection. It emits the exact embedded schema for review. Legacy migration tooling and history tied to the private deployment are not part of the initial clean-install distribution. Existing installations must not use this as an upgrade or recovery procedure.

For a dedicated local development database only, --init-empty-local-db is a one-shot initializer (not a server). Create an empty PostgreSQL database named agentbot_local_<suffix> with a dedicated non-elevated owner. Set AGENTBOT_INIT_DATABASE and AGENTBOT_INIT_OWNER to its exact name and owner; supply DATABASE_URL or DATABASE_URL_FILE as an explicit postgresql URL with IP loopback, port, owner credentials and sslmode=disable. It rejects non-local targets, production mode, inherited connection alternatives, elevated roles, other sessions and existing user objects. Run only on a disposable, exclusively controlled instance; loopback must not be a tunnel to another environment. The schema is applied in one transaction and no accounts are automatically granted. Use AUTO_MIGRATE=false for subsequent runtime startup.

This local path is not a production privilege setup. Production requires separate migration/runtime identities and reviewed scoped grants; the old deployment-specific migration runner is retained privately. PostgreSQL execution of the initializer remains unverified until a disposable database is available.

### Offline configuration preflight

Run the reviewed binary with --check-config to validate configuration without connecting to PostgreSQL, starting the server, starting providers, or running schema changes. The report never returns database URLs, secrets or filesystem paths. A frontend status of entry_present means only that a regular nonempty index.html exists; it is not proof that the assets were built or the UI works. AI configuration_present is not proof of a live provider connection. Database and schema readiness must be checked separately after explicit initialization.

## Persistent workspace voice

An active voice call stays attached to its original agent and workspace while navigating between chats or sections. The dock collapses on navigation; expand it to type directly into the voice conversation, or open the agent's regular chat. Other agents' chats remain usable. The normal chat and call transcript are separate histories. The same socket retains up to three recent successful turns within a bounded prompt budget; a reconnect starts a new context without replaying messages. The call closes when its workspace or authentication boundary changes, or the participant disappears.

Voice is still turn-based, not full-duplex. Explicit microphone activation is required for each turn. Premium recording may finish after a detected pause (configurable, browser-dependent), or be sent manually; device recognition and text remain alternatives. Audio playback can be muted independently of capture. No automatic microphone restart or cross-workspace context transfer occurs. The client retains a bounded transcript in memory during navigation only. Live browser microphone, playback and provider interoperability require functional testing with a built frontend; the dock is not a claim of certified full-duplex or background-tab operation.
