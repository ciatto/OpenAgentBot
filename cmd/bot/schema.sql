CREATE TABLE IF NOT EXISTS bot_sessions(key text PRIMARY KEY,value bytea NOT NULL,expires_at timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS bot_workspaces(id text PRIMARY KEY,organization_id text NOT NULL,application_id text NOT NULL,owner_subject text NOT NULL,created_at timestamptz NOT NULL DEFAULT now(),UNIQUE(organization_id,application_id,owner_subject));
CREATE TABLE IF NOT EXISTS bots(workspace_id text NOT NULL REFERENCES bot_workspaces(id),id text NOT NULL,name text NOT NULL,nickname text NOT NULL,instructions text NOT NULL,memory text NOT NULL DEFAULT '',status text NOT NULL DEFAULT 'active',revision bigint NOT NULL DEFAULT 1,created_at timestamptz NOT NULL DEFAULT now(),updated_at timestamptz NOT NULL DEFAULT now(),PRIMARY KEY(workspace_id,id),UNIQUE(workspace_id,nickname),CHECK(status IN ('active','paused')));
CREATE TABLE IF NOT EXISTS bot_groups(workspace_id text NOT NULL REFERENCES bot_workspaces(id),id text NOT NULL,name text NOT NULL,context text NOT NULL DEFAULT '',members jsonb NOT NULL,revision bigint NOT NULL DEFAULT 1,created_at timestamptz NOT NULL DEFAULT now(),PRIMARY KEY(workspace_id,id));
CREATE TABLE IF NOT EXISTS bot_messages(seq bigserial PRIMARY KEY,id text NOT NULL,workspace_id text NOT NULL REFERENCES bot_workspaces(id),channel_id text NOT NULL,sender_id text NOT NULL,sender_name text NOT NULL,role text NOT NULL,content text NOT NULL,status text NOT NULL DEFAULT 'complete',task_id text NOT NULL DEFAULT '',created_at timestamptz NOT NULL DEFAULT now(),UNIQUE(workspace_id,id));
CREATE INDEX IF NOT EXISTS bot_messages_channel ON bot_messages(workspace_id,channel_id,seq DESC);
CREATE TABLE IF NOT EXISTS bot_tasks(id text PRIMARY KEY,workspace_id text NOT NULL REFERENCES bot_workspaces(id),channel_id text NOT NULL,bot_id text NOT NULL,sender_id text NOT NULL DEFAULT '',input text NOT NULL,status text NOT NULL DEFAULT 'queued',session_id bytea NOT NULL,root_id text NOT NULL,depth int NOT NULL DEFAULT 0,request_key text NOT NULL,fingerprint text NOT NULL,lease_until timestamptz,revision bigint NOT NULL DEFAULT 0,error_code text NOT NULL DEFAULT '',created_at timestamptz NOT NULL DEFAULT now(),completed_at timestamptz,UNIQUE(workspace_id,request_key),CHECK(status IN ('queued','running','succeeded','failed','cancelled','interrupted')));
CREATE INDEX IF NOT EXISTS bot_tasks_queue ON bot_tasks(status,created_at);
CREATE TABLE IF NOT EXISTS bot_events(seq bigserial PRIMARY KEY,workspace_id text NOT NULL,channel_id text NOT NULL,event_type text NOT NULL,data jsonb NOT NULL,created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS bot_events_workspace ON bot_events(workspace_id,seq);
CREATE TABLE IF NOT EXISTS bot_audit(seq bigserial PRIMARY KEY,workspace_id text NOT NULL,actor_id text NOT NULL,action text NOT NULL,resource_id text NOT NULL,revision bigint,created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS bot_plugins(workspace_id text NOT NULL REFERENCES bot_workspaces(id),id text NOT NULL,name text NOT NULL,endpoint text NOT NULL,auth_type text NOT NULL,credential bytea NOT NULL,tools jsonb NOT NULL DEFAULT '[]',grants jsonb NOT NULL DEFAULT '{}',enabled boolean NOT NULL DEFAULT true,created_at timestamptz NOT NULL DEFAULT now(),PRIMARY KEY(workspace_id,id));

ALTER TABLE bot_tasks ADD COLUMN IF NOT EXISTS is_callback boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS bot_revisions(workspace_id text NOT NULL REFERENCES bot_workspaces(id),resource_id text NOT NULL,revision bigint NOT NULL,kind text NOT NULL,snapshot jsonb NOT NULL,created_at timestamptz NOT NULL DEFAULT now(),PRIMARY KEY(workspace_id,resource_id,revision));

CREATE TABLE IF NOT EXISTS bot_schedules (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL,
 bot_id text NOT NULL, definition jsonb NOT NULL, status text NOT NULL DEFAULT 'active',
 revision bigint NOT NULL DEFAULT 1, next_run_at timestamptz, session_id bytea NOT NULL,
 authorized_until timestamptz NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id), FOREIGN KEY(workspace_id,bot_id) REFERENCES bots(workspace_id,id),
 CHECK(status IN ('active','paused','auth_required','completed','archived'))
);
CREATE INDEX IF NOT EXISTS bot_schedules_due ON bot_schedules(next_run_at) WHERE status='active';
CREATE TABLE IF NOT EXISTS bot_schedule_runs (
 workspace_id text NOT NULL, id text NOT NULL, schedule_id text NOT NULL, root_id text NOT NULL,
 status text NOT NULL DEFAULT 'running', due_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(), completed_at timestamptz,
 PRIMARY KEY(workspace_id,id), FOREIGN KEY(workspace_id,schedule_id) REFERENCES bot_schedules(workspace_id,id),
 UNIQUE(workspace_id,schedule_id,due_at), UNIQUE(workspace_id,root_id), CHECK(status IN ('running','succeeded','failed'))
);
CREATE UNIQUE INDEX IF NOT EXISTS bot_schedule_one_running ON bot_schedule_runs(workspace_id,schedule_id) WHERE status='running';
CREATE INDEX IF NOT EXISTS bot_tasks_chain ON bot_tasks(workspace_id,root_id);
CREATE TABLE IF NOT EXISTS bot_schedule_reports (
 workspace_id text NOT NULL, run_id text NOT NULL, task_id text NOT NULL REFERENCES bot_tasks(id),
 PRIMARY KEY(workspace_id,run_id,task_id), FOREIGN KEY(workspace_id,run_id) REFERENCES bot_schedule_runs(workspace_id,id)
);

-- execution foundation v0.9

ALTER TABLE bots ADD COLUMN IF NOT EXISTS role text NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS capabilities jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE bots ADD COLUMN IF NOT EXISTS responsibilities jsonb NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE bot_tasks ADD COLUMN IF NOT EXISTS outcome text NOT NULL DEFAULT '';
ALTER TABLE bot_tasks ADD COLUMN IF NOT EXISTS result_summary text NOT NULL DEFAULT '';
ALTER TABLE bot_tasks DROP CONSTRAINT IF EXISTS bot_tasks_status_check;
ALTER TABLE bot_tasks ADD CONSTRAINT bot_tasks_status_check CHECK(status IN ('queued','running','awaiting_approval','succeeded','failed','cancelled','interrupted'));
ALTER TABLE bot_tasks DROP CONSTRAINT IF EXISTS bot_tasks_outcome_check;
ALTER TABLE bot_tasks ADD CONSTRAINT bot_tasks_outcome_check CHECK(outcome IN ('','completed','partial','blocked','waiting','failed'));

CREATE TABLE IF NOT EXISTS bot_memory_items (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL,
 bot_id text NOT NULL DEFAULT '', kind text NOT NULL, title text NOT NULL, content text NOT NULL,
 status text NOT NULL DEFAULT 'open', source_task_id text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id),
 CHECK(kind IN ('project','decision','pending','delivery','source','note')),
 CHECK(status IN ('open','done','archived'))
);
CREATE INDEX IF NOT EXISTS bot_memory_items_recent ON bot_memory_items(workspace_id,bot_id,created_at DESC);

CREATE TABLE IF NOT EXISTS bot_skills (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL,
 bot_id text NOT NULL DEFAULT '', name text NOT NULL, description text NOT NULL DEFAULT '',
 procedure text NOT NULL, source_task_id text NOT NULL DEFAULT '', usage_count bigint NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id), UNIQUE(workspace_id,bot_id,name)
);
CREATE INDEX IF NOT EXISTS bot_skills_recent ON bot_skills(workspace_id,bot_id,updated_at DESC);

CREATE TABLE IF NOT EXISTS bot_action_policies (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL,
 bot_id text NOT NULL DEFAULT '', action text NOT NULL DEFAULT '*', plugin_id text NOT NULL DEFAULT '',
 tool text NOT NULL DEFAULT '', mode text NOT NULL, created_by text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id),
 CHECK(mode IN ('allow','confirm','deny'))
);
CREATE INDEX IF NOT EXISTS bot_action_policies_lookup ON bot_action_policies(workspace_id,bot_id,action,plugin_id,tool,updated_at DESC);

CREATE TABLE IF NOT EXISTS bot_approvals (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL, task_id text NOT NULL REFERENCES bot_tasks(id),
 bot_id text NOT NULL, action text NOT NULL, plugin_id text NOT NULL DEFAULT '', tool text NOT NULL DEFAULT '',
 fingerprint text NOT NULL, request jsonb NOT NULL, status text NOT NULL DEFAULT 'pending',
 created_at timestamptz NOT NULL DEFAULT now(), resolved_at timestamptz,
 PRIMARY KEY(workspace_id,id),
 CHECK(status IN ('pending','approved','denied','consumed'))
);
CREATE INDEX IF NOT EXISTS bot_approvals_task ON bot_approvals(workspace_id,task_id,created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS bot_approvals_open ON bot_approvals(workspace_id,task_id,fingerprint) WHERE status IN ('pending','approved');

CREATE TABLE IF NOT EXISTS bot_action_receipts (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL, task_id text NOT NULL REFERENCES bot_tasks(id),
 bot_id text NOT NULL, step int NOT NULL, action text NOT NULL, plugin_id text NOT NULL DEFAULT '',
 tool text NOT NULL DEFAULT '', status text NOT NULL, summary text NOT NULL DEFAULT '', request_hash text NOT NULL,
 duration_ms bigint NOT NULL DEFAULT 0, approval_id text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id),
 CHECK(status IN ('succeeded','failed','denied','approval_required','executing','unknown','not_executed'))
);
ALTER TABLE bot_action_receipts DROP CONSTRAINT IF EXISTS bot_action_receipts_status_check;
ALTER TABLE bot_action_receipts ADD CONSTRAINT bot_action_receipts_status_check
 CHECK(status IN ('succeeded','failed','denied','approval_required','executing','unknown','not_executed'));
CREATE INDEX IF NOT EXISTS bot_action_receipts_task ON bot_action_receipts(workspace_id,task_id,created_at);
CREATE UNIQUE INDEX IF NOT EXISTS bot_action_receipts_inflight
 ON bot_action_receipts(workspace_id,task_id,request_hash) WHERE status IN ('executing','unknown');

CREATE TABLE IF NOT EXISTS bot_ai_runs (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL, task_id text NOT NULL REFERENCES bot_tasks(id),
 bot_id text NOT NULL, phase text NOT NULL, model_alias text NOT NULL, model_resolved text NOT NULL DEFAULT '',
 provider text NOT NULL DEFAULT '', request_id text NOT NULL DEFAULT '', latency_ms bigint NOT NULL DEFAULT 0, input_chars int NOT NULL DEFAULT 0,
 output_chars int NOT NULL DEFAULT 0, input_tokens bigint NOT NULL DEFAULT 0, output_tokens bigint NOT NULL DEFAULT 0,
 cost_micros bigint NOT NULL DEFAULT 0, cost_known boolean NOT NULL DEFAULT false, success boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_ai_runs_recent ON bot_ai_runs(workspace_id,created_at DESC);
ALTER TABLE bot_ai_runs ADD COLUMN IF NOT EXISTS request_id text NOT NULL DEFAULT '';
ALTER TABLE bot_ai_runs ADD COLUMN IF NOT EXISTS prompt_tokens_raw bigint NOT NULL DEFAULT 0;
ALTER TABLE bot_ai_runs ADD COLUMN IF NOT EXISTS cached_input_tokens bigint NOT NULL DEFAULT 0;
ALTER TABLE bot_ai_runs ADD COLUMN IF NOT EXISTS cache_creation_input_tokens bigint NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS bot_response_feedback (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL, task_id text NOT NULL REFERENCES bot_tasks(id),
 message_id text NOT NULL DEFAULT '', actor_id text NOT NULL, rating smallint NOT NULL, reason text NOT NULL DEFAULT '',
 note text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id), UNIQUE(workspace_id,task_id,actor_id), CHECK(rating IN (-1,1))
);
CREATE INDEX IF NOT EXISTS bot_response_feedback_task ON bot_response_feedback(workspace_id,task_id,updated_at DESC);


CREATE TABLE IF NOT EXISTS bot_plugin_oauth_states (
 state_hash text PRIMARY KEY,
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 payload bytea NOT NULL,
 expires_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS bot_plugin_oauth_states_expiry ON bot_plugin_oauth_states(expires_at);
ALTER TABLE bot_tasks ADD COLUMN IF NOT EXISTS execution_brief jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE bot_tasks ADD COLUMN IF NOT EXISTS execution_budget jsonb NOT NULL DEFAULT '{"max_steps":8,"max_delegations":3,"max_tool_failures":2}'::jsonb;
ALTER TABLE bot_action_receipts ADD COLUMN IF NOT EXISTS evidence jsonb NOT NULL DEFAULT '{}'::jsonb;

-- community Agent Skills runtime v1.6
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS source_kind text NOT NULL DEFAULT 'learned';
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS source_ref text NOT NULL DEFAULT '';
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS source_version text NOT NULL DEFAULT '';
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS format_version text NOT NULL DEFAULT 'ciatto/v1';
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS license text NOT NULL DEFAULT '';
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS compatibility text NOT NULL DEFAULT '';
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS allowed_tools text NOT NULL DEFAULT '';
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS metadata jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS trust_level text NOT NULL DEFAULT 'workspace';
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS content_hash text NOT NULL DEFAULT '';
ALTER TABLE bot_skills ADD COLUMN IF NOT EXISTS enabled boolean NOT NULL DEFAULT true;
ALTER TABLE bot_skills DROP CONSTRAINT IF EXISTS bot_skills_source_kind_check;
ALTER TABLE bot_skills ADD CONSTRAINT bot_skills_source_kind_check CHECK(source_kind IN ('learned','community','official','ciatto','imported'));
ALTER TABLE bot_skills DROP CONSTRAINT IF EXISTS bot_skills_trust_level_check;
ALTER TABLE bot_skills ADD CONSTRAINT bot_skills_trust_level_check CHECK(trust_level IN ('workspace','community','verified','official','restricted','blocked'));
CREATE INDEX IF NOT EXISTS bot_skills_routing ON bot_skills(workspace_id,bot_id,enabled,updated_at DESC);
CREATE TABLE IF NOT EXISTS bot_skill_usages (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL,
 task_id text NOT NULL DEFAULT '', bot_id text NOT NULL DEFAULT '', skill_id text NOT NULL,
 objective text NOT NULL DEFAULT '', score int NOT NULL DEFAULT 0, source_kind text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(workspace_id,id),
 FOREIGN KEY(workspace_id,skill_id) REFERENCES bot_skills(workspace_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS bot_skill_usages_skill ON bot_skill_usages(workspace_id,skill_id,created_at DESC);
CREATE INDEX IF NOT EXISTS bot_skill_usages_task ON bot_skill_usages(workspace_id,task_id,created_at DESC);

-- Workspace tenancy (1.10.0): access only through explicit membership.
ALTER TABLE bot_workspaces ADD COLUMN IF NOT EXISTS status text NOT NULL DEFAULT 'active';
ALTER TABLE bot_workspaces DROP CONSTRAINT IF EXISTS bot_workspaces_status_check;
ALTER TABLE bot_workspaces ADD CONSTRAINT bot_workspaces_status_check CHECK(status IN ('active','suspended'));
CREATE TABLE IF NOT EXISTS bot_workspace_members (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 issuer text NOT NULL CHECK(issuer<>'' AND length(issuer)<=512),
 subject text NOT NULL CHECK(subject<>'' AND length(subject)<=512),
 role text NOT NULL CHECK(role IN ('owner','member')),
 status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','revoked')),
 email text NOT NULL DEFAULT '' CHECK(email=lower(btrim(email)) AND length(email)<=254),
 display_name text NOT NULL DEFAULT '' CHECK(length(display_name)<=160),
 added_by text NOT NULL CHECK(added_by<>''),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 revoked_at timestamptz,
 PRIMARY KEY(workspace_id,id),
 UNIQUE(workspace_id,issuer,subject),
 CONSTRAINT bot_workspace_members_revocation CHECK((status='revoked')=(revoked_at IS NOT NULL)),
 CONSTRAINT bot_workspace_members_owner_active CHECK(role<>'owner' OR status='active')
);
CREATE INDEX IF NOT EXISTS bot_workspace_members_identity ON bot_workspace_members(issuer,subject) WHERE status='active';
CREATE TABLE IF NOT EXISTS bot_workspace_invites (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 email text NOT NULL CHECK(email=lower(btrim(email)) AND length(email) BETWEEN 3 AND 254 AND position('@' in email)>1),
 role text NOT NULL DEFAULT 'member' CHECK(role='member'),
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','accepted','revoked')),
 invited_by text NOT NULL CHECK(invited_by<>''),
 accepted_subject text NOT NULL DEFAULT '',
 expires_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id),
 CONSTRAINT bot_workspace_invites_acceptance CHECK((status='accepted')=(accepted_subject<>''))
);
CREATE UNIQUE INDEX IF NOT EXISTS bot_workspace_invites_pending ON bot_workspace_invites(workspace_id,email) WHERE status='pending';
CREATE INDEX IF NOT EXISTS bot_workspace_invites_email ON bot_workspace_invites(email) WHERE status='pending';

-- Ciatto Bot v2.0 (OpenBot Parity Foundation):
-- Multi-provider accounts & sessions, autonomous governance, side threads,
-- FIFO message queues, sidebar folders, unread cursors, hybrid paired runners,
-- and workspace runtime settings.
ALTER TABLE bots ADD COLUMN IF NOT EXISTS provider_id text NOT NULL DEFAULT 'ciatto_ai';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS provider_account_id text NOT NULL DEFAULT 'default';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS model_id text NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS reasoning_effort text NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS backup_models jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE bots ADD COLUMN IF NOT EXISTS autonomy_mode text NOT NULL DEFAULT 'autonomous';
ALTER TABLE bots DROP CONSTRAINT IF EXISTS bots_autonomy_mode_check;
ALTER TABLE bots ADD CONSTRAINT bots_autonomy_mode_check CHECK(autonomy_mode IN ('autonomous','supervised','enterprise'));
ALTER TABLE bots ADD COLUMN IF NOT EXISTS workspace_dir text NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS runner_id text NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS folder_id text NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS avatar_color text NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS hidden boolean NOT NULL DEFAULT false;

ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS thread_id text NOT NULL DEFAULT 'main';
ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS thinking text NOT NULL DEFAULT '';
ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS tool_calls jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS attachments jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS reactions jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS reply_to_id text NOT NULL DEFAULT '';
ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS pinned boolean NOT NULL DEFAULT false;
ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS quiet boolean NOT NULL DEFAULT false;
ALTER TABLE bot_messages ADD COLUMN IF NOT EXISTS metadata jsonb NOT NULL DEFAULT '{}'::jsonb;
CREATE INDEX IF NOT EXISTS bot_messages_thread ON bot_messages(workspace_id,channel_id,thread_id,seq DESC);

ALTER TABLE bot_tasks ADD COLUMN IF NOT EXISTS thread_id text NOT NULL DEFAULT 'main';
ALTER TABLE bot_tasks ADD COLUMN IF NOT EXISTS provider_id text NOT NULL DEFAULT '';
ALTER TABLE bot_tasks ADD COLUMN IF NOT EXISTS model_id text NOT NULL DEFAULT '';
ALTER TABLE bot_tasks ADD COLUMN IF NOT EXISTS runner_id text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS bot_provider_accounts (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 provider_id text NOT NULL,
 id text NOT NULL,
 label text NOT NULL DEFAULT '',
 email text NOT NULL DEFAULT '',
 plan_type text NOT NULL DEFAULT '',
 auth_method text NOT NULL DEFAULT 'cli',
 state_dir text NOT NULL DEFAULT '',
 endpoint_url text NOT NULL DEFAULT '',
 command text NOT NULL DEFAULT '',
 args jsonb NOT NULL DEFAULT '[]'::jsonb,
 secret_encrypted bytea NOT NULL DEFAULT ''::bytea,
 env_json jsonb NOT NULL DEFAULT '{}'::jsonb,
 status text NOT NULL DEFAULT 'ready',
 rate_limit_until timestamptz,
 usage_json jsonb NOT NULL DEFAULT '{}'::jsonb,
 priority int NOT NULL DEFAULT 0,
 enabled boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,provider_id,id)
);
CREATE INDEX IF NOT EXISTS bot_provider_accounts_priority ON bot_provider_accounts(workspace_id,provider_id,priority,created_at);

CREATE TABLE IF NOT EXISTS bot_provider_sessions (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 bot_id text NOT NULL,
 channel_id text NOT NULL,
 thread_id text NOT NULL DEFAULT 'main',
 provider_id text NOT NULL,
 account_id text NOT NULL DEFAULT 'default',
 native_session_id text NOT NULL DEFAULT '',
 model_id text NOT NULL DEFAULT '',
 reasoning_effort text NOT NULL DEFAULT '',
 context_used_tokens bigint NOT NULL DEFAULT 0,
 context_window_tokens bigint NOT NULL DEFAULT 0,
 context_breakdown jsonb NOT NULL DEFAULT '{}'::jsonb,
 last_compacted_at timestamptz,
 tool_fingerprint text NOT NULL DEFAULT '',
 active boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,bot_id,channel_id,thread_id)
);

CREATE TABLE IF NOT EXISTS bot_threads (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 bot_id text NOT NULL,
 channel_id text NOT NULL,
 title text NOT NULL DEFAULT '',
 status text NOT NULL DEFAULT 'open' CHECK(status IN ('open','archived')),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_threads_bot ON bot_threads(workspace_id,bot_id,status,updated_at DESC);

CREATE TABLE IF NOT EXISTS bot_message_queue (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 channel_id text NOT NULL,
 thread_id text NOT NULL DEFAULT 'main',
 bot_id text NOT NULL,
 sender_id text NOT NULL DEFAULT '',
 content text NOT NULL,
 attachments jsonb NOT NULL DEFAULT '[]'::jsonb,
 position bigserial NOT NULL,
 status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','paused','dispatched','steered','cancelled')),
 task_id text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_message_queue_lookup ON bot_message_queue(workspace_id,bot_id,channel_id,thread_id,status,position);

CREATE TABLE IF NOT EXISTS bot_sidebar_folders (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 color text NOT NULL DEFAULT '',
 sort_order int NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_channel_reads (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 actor_subject text NOT NULL,
 channel_id text NOT NULL,
 last_read_seq bigint NOT NULL DEFAULT 0,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,actor_subject,channel_id)
);

CREATE TABLE IF NOT EXISTS bot_runners (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 os text NOT NULL DEFAULT '',
 arch text NOT NULL DEFAULT '',
 hostname text NOT NULL DEFAULT '',
 token_hash text NOT NULL UNIQUE,
 capabilities jsonb NOT NULL DEFAULT '{}'::jsonb,
 status text NOT NULL DEFAULT 'offline' CHECK(status IN ('online','offline','revoked')),
 last_seen_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_workspace_settings (
 workspace_id text PRIMARY KEY REFERENCES bot_workspaces(id),
 settings jsonb NOT NULL DEFAULT '{}'::jsonb,
 updated_at timestamptz NOT NULL DEFAULT now()
);

-- Phase 4-7 Foundation: Credential Vault, Visual DAG Workflows, Local API Tokens, External Channels & CRM

CREATE TABLE IF NOT EXISTS bot_vault_credentials (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 bot_id text NOT NULL DEFAULT '',
 domain text NOT NULL DEFAULT '',
 label text NOT NULL,
 username text NOT NULL DEFAULT '',
 secret_encrypted bytea NOT NULL,
 totp_encrypted bytea NOT NULL DEFAULT ''::bytea,
 notes text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_vault_credentials_lookup ON bot_vault_credentials(workspace_id,bot_id,domain);

CREATE TABLE IF NOT EXISTS bot_workflows (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 description text NOT NULL DEFAULT '',
 bot_id text NOT NULL DEFAULT '',
 enabled boolean NOT NULL DEFAULT true,
 trigger_kind text NOT NULL DEFAULT 'manual' CHECK(trigger_kind IN ('manual','cron','webhook')),
 trigger_config jsonb NOT NULL DEFAULT '{}'::jsonb,
 nodes jsonb NOT NULL DEFAULT '[]'::jsonb,
 edges jsonb NOT NULL DEFAULT '[]'::jsonb,
 webhook_secret_hash text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_workflows_lookup ON bot_workflows(workspace_id,enabled,trigger_kind);

CREATE TABLE IF NOT EXISTS bot_workflow_runs (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 workflow_id text NOT NULL,
 status text NOT NULL DEFAULT 'running' CHECK(status IN ('running','succeeded','failed')),
 trigger_source text NOT NULL DEFAULT 'manual',
 input_json jsonb NOT NULL DEFAULT '{}'::jsonb,
 node_states jsonb NOT NULL DEFAULT '[]'::jsonb,
 output_text text NOT NULL DEFAULT '',
 error_message text NOT NULL DEFAULT '',
 started_at timestamptz NOT NULL DEFAULT now(),
 completed_at timestamptz,
 PRIMARY KEY(workspace_id,id),
 FOREIGN KEY(workspace_id,workflow_id) REFERENCES bot_workflows(workspace_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS bot_workflow_runs_lookup ON bot_workflow_runs(workspace_id,workflow_id,started_at DESC);

-- A signed GitHub delivery is one-shot. A duplicate with a forged unsigned
-- X-GitHub-Delivery must collide on the SHA-256 of the signed body as well.
CREATE TABLE IF NOT EXISTS bot_github_deliveries (
 workspace_id text NOT NULL,
 workflow_id text NOT NULL,
 delivery_id text NOT NULL,
 event text NOT NULL,
 payload_sha256 text NOT NULL,
 status text NOT NULL DEFAULT 'claimed' CHECK(status IN ('claimed','recorded')),
 run_id text NOT NULL DEFAULT '',
 run_status text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,workflow_id,delivery_id),
 UNIQUE(workspace_id,workflow_id,payload_sha256),
 FOREIGN KEY(workspace_id,workflow_id) REFERENCES bot_workflows(workspace_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS bot_github_deliveries_recent ON bot_github_deliveries(workspace_id,workflow_id,created_at DESC);

-- Every GitHub mutation must be approved once for its exact workflow revision
-- and request hash, then reserved durably before the first external POST.
CREATE TABLE IF NOT EXISTS bot_workflow_github_writes (
 workspace_id text NOT NULL,
 workflow_id text NOT NULL,
 approval_run_id text NOT NULL,
 node_id text NOT NULL,
 workflow_version int NOT NULL,
 approver_subject text NOT NULL,
 request_hash text NOT NULL,
 action text NOT NULL CHECK(action IN ('comment_pr','create_issue')),
 repo text NOT NULL,
 target_number int NOT NULL DEFAULT 0,
 status text NOT NULL DEFAULT 'approved'
   CHECK(status IN ('approved','executing','unknown','succeeded')),
 external_id text NOT NULL DEFAULT '',
 external_url text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,workflow_id,approval_run_id,node_id),
 FOREIGN KEY(workspace_id,workflow_id) REFERENCES bot_workflows(workspace_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS bot_workflow_github_writes_recent
 ON bot_workflow_github_writes(workspace_id,workflow_id,created_at DESC);

CREATE TABLE IF NOT EXISTS bot_api_tokens (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 token_hash text NOT NULL UNIQUE,
 scopes jsonb NOT NULL DEFAULT '["read","write"]'::jsonb,
 last_used_at timestamptz,
 revoked_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_api_tokens_lookup ON bot_api_tokens(workspace_id,created_at DESC);

CREATE TABLE IF NOT EXISTS bot_external_channels (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 platform text NOT NULL CHECK(platform IN ('whatsapp','telegram','discord','slack')),
 label text NOT NULL,
 bot_id text NOT NULL DEFAULT '',
 channel_id text NOT NULL DEFAULT '',
 enabled boolean NOT NULL DEFAULT true,
 config_json jsonb NOT NULL DEFAULT '{}'::jsonb,
 secret_encrypted bytea NOT NULL DEFAULT ''::bytea,
 webhook_secret_hash text NOT NULL DEFAULT '',
 owner_external_id text NOT NULL DEFAULT '',
 allow_delegation boolean NOT NULL DEFAULT false,
 status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','error')),
 last_event_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_external_channels_lookup ON bot_external_channels(workspace_id,platform,enabled);

CREATE TABLE IF NOT EXISTS bot_external_messages (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 connector_id text NOT NULL,
 platform text NOT NULL,
 external_chat_id text NOT NULL DEFAULT '',
 external_sender_id text NOT NULL DEFAULT '',
 sender_name text NOT NULL DEFAULT '',
 direction text NOT NULL CHECK(direction IN ('inbound','outbound')),
 content text NOT NULL,
 internal_task_id text NOT NULL DEFAULT '',
 metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_external_messages_lookup ON bot_external_messages(workspace_id,connector_id,created_at DESC);

CREATE TABLE IF NOT EXISTS bot_crm_contacts (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 email text NOT NULL DEFAULT '',
 phone text NOT NULL DEFAULT '',
 company text NOT NULL DEFAULT '',
 stage text NOT NULL DEFAULT 'lead' CHECK(stage IN ('lead','qualified','proposal','customer','archived')),
 tags jsonb NOT NULL DEFAULT '[]'::jsonb,
 external_handles jsonb NOT NULL DEFAULT '{}'::jsonb,
 notes text NOT NULL DEFAULT '',
 owner_bot_id text NOT NULL DEFAULT '',
 last_contact_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_crm_contacts_lookup ON bot_crm_contacts(workspace_id,stage,updated_at DESC);

CREATE TABLE IF NOT EXISTS bot_crm_interactions (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 contact_id text NOT NULL,
 channel text NOT NULL DEFAULT 'note',
 direction text NOT NULL DEFAULT 'outbound' CHECK(direction IN ('inbound','outbound','note')),
 summary text NOT NULL,
 sentiment text NOT NULL DEFAULT 'neutral',
 metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id),
 FOREIGN KEY(workspace_id,contact_id) REFERENCES bot_crm_contacts(workspace_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS bot_crm_interactions_lookup ON bot_crm_interactions(workspace_id,contact_id,created_at DESC);

-- Ciatto Bot v3.0: Full OpenBot Parity + Enterprise Superiority Schema (Stages 1-6)

-- Stage 1: Marketplace, Apps (MCP+Skills), Immutable Skill Revisions & Multi-Skill Packs
CREATE TABLE IF NOT EXISTS bot_marketplace_listings (
 id text PRIMARY KEY,
 workspace_id text NOT NULL DEFAULT '',
 slug text NOT NULL UNIQUE,
 kind text NOT NULL CHECK(kind IN ('agent','skill','app','template','skill_pack')),
 title text NOT NULL,
 summary text NOT NULL DEFAULT '',
 description text NOT NULL DEFAULT '',
 category text NOT NULL DEFAULT 'general',
 author_name text NOT NULL DEFAULT 'Ciatto',
 author_subject text NOT NULL DEFAULT '',
 visibility text NOT NULL DEFAULT 'public' CHECK(visibility IN ('public','workspace','unlisted')),
 version text NOT NULL DEFAULT '1.0.0',
 price_cents int NOT NULL DEFAULT 0,
 currency text NOT NULL DEFAULT 'USD',
 revenue_share_bps int NOT NULL DEFAULT 8000,
 install_count int NOT NULL DEFAULT 0,
 rating_avg double precision NOT NULL DEFAULT 5.0,
 manifest jsonb NOT NULL DEFAULT '{}'::jsonb,
 share_token text NOT NULL DEFAULT '',
 published boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS bot_marketplace_listings_lookup ON bot_marketplace_listings(published,visibility,kind,category);

CREATE TABLE IF NOT EXISTS bot_marketplace_installs (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 listing_id text NOT NULL,
 target_bot_id text NOT NULL DEFAULT '',
 installed_version text NOT NULL DEFAULT '1.0.0',
 granted_permissions jsonb NOT NULL DEFAULT '[]'::jsonb,
 local_modified boolean NOT NULL DEFAULT false,
 content_hash text NOT NULL DEFAULT '',
 auto_update boolean NOT NULL DEFAULT false,
 installed_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_marketplace_installs_lookup ON bot_marketplace_installs(workspace_id,listing_id);

CREATE TABLE IF NOT EXISTS bot_skill_revisions (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 skill_id text NOT NULL,
 revision int NOT NULL,
 name text NOT NULL,
 description text NOT NULL DEFAULT '',
 procedure text NOT NULL,
 metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
 content_hash text NOT NULL DEFAULT '',
 created_by text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,skill_id,revision)
);
CREATE INDEX IF NOT EXISTS bot_skill_revisions_lookup ON bot_skill_revisions(workspace_id,skill_id,revision DESC);

CREATE TABLE IF NOT EXISTS bot_skill_packs (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 slug text NOT NULL DEFAULT '',
 name text NOT NULL,
 source_url text NOT NULL DEFAULT '',
 version text NOT NULL DEFAULT '1.0.0',
 skill_ids jsonb NOT NULL DEFAULT '[]'::jsonb,
 checksum text NOT NULL DEFAULT '',
 locked_hashes jsonb NOT NULL DEFAULT '{}'::jsonb,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_skill_packs_lookup ON bot_skill_packs(workspace_id,slug);

-- Stage 2: Managed Provider Runtimes & Advanced Browser (Profiles, Proxies, Recordings, Human Handoffs)
CREATE TABLE IF NOT EXISTS bot_provider_runtimes (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 provider_id text NOT NULL,
 active_version text NOT NULL DEFAULT '',
 installed_versions jsonb NOT NULL DEFAULT '[]'::jsonb,
 binary_path text NOT NULL DEFAULT '',
 install_status text NOT NULL DEFAULT 'not_installed',
 last_checked_at timestamptz,
 diagnostics_json jsonb NOT NULL DEFAULT '{}'::jsonb,
 provider_settings jsonb NOT NULL DEFAULT '{}'::jsonb,
 PRIMARY KEY(workspace_id,provider_id)
);

CREATE TABLE IF NOT EXISTS bot_browser_profiles (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 shared boolean NOT NULL DEFAULT true,
 proxy_url text NOT NULL DEFAULT '',
 exit_runner_id text NOT NULL DEFAULT '',
 idle_suspend_seconds int NOT NULL DEFAULT 300,
 user_agent text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_browser_recordings (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 bot_id text NOT NULL DEFAULT '',
 profile_id text NOT NULL DEFAULT '',
 name text NOT NULL,
 start_url text NOT NULL DEFAULT '',
 steps jsonb NOT NULL DEFAULT '[]'::jsonb,
 status text NOT NULL DEFAULT 'recording' CHECK(status IN ('recording','saved')),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_browser_handoffs (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 bot_id text NOT NULL DEFAULT '',
 profile_id text NOT NULL DEFAULT '',
 tab_id text NOT NULL DEFAULT '',
 reason text NOT NULL CHECK(reason IN ('login','captcha','confirmation','auth_prompt')),
 url text NOT NULL DEFAULT '',
 message text NOT NULL DEFAULT '',
 status text NOT NULL DEFAULT 'waiting' CHECK(status IN ('waiting','resolved','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 resolved_at timestamptz,
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_browser_handoffs_lookup ON bot_browser_handoffs(workspace_id,bot_id,status,created_at DESC);

-- Stage 3: Advanced Workflows (Loops, Versioning, Folders, Checkpoints, Approvals, GitHub Triggers) & Team Orchestration
ALTER TABLE bot_workflows ADD COLUMN IF NOT EXISTS folder_id text NOT NULL DEFAULT '';
ALTER TABLE bot_workflows ADD COLUMN IF NOT EXISTS current_version int NOT NULL DEFAULT 1;
ALTER TABLE bot_workflows ADD COLUMN IF NOT EXISTS quiet_rules jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE bot_workflows ADD COLUMN IF NOT EXISTS github_config jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE bot_workflows DROP CONSTRAINT IF EXISTS bot_workflows_trigger_kind_check;
ALTER TABLE bot_workflows ADD CONSTRAINT bot_workflows_trigger_kind_check CHECK(trigger_kind IN ('manual','cron','webhook','github'));

CREATE TABLE IF NOT EXISTS bot_workflow_versions (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 workflow_id text NOT NULL,
 version int NOT NULL,
 name text NOT NULL,
 trigger_kind text NOT NULL DEFAULT 'manual',
 trigger_config jsonb NOT NULL DEFAULT '{}'::jsonb,
 nodes jsonb NOT NULL DEFAULT '[]'::jsonb,
 edges jsonb NOT NULL DEFAULT '[]'::jsonb,
 change_note text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,workflow_id,version)
);

ALTER TABLE bot_workflow_runs DROP CONSTRAINT IF EXISTS bot_workflow_runs_status_check;
ALTER TABLE bot_workflow_runs ADD CONSTRAINT bot_workflow_runs_status_check CHECK(status IN ('running','succeeded','failed','awaiting_approval','paused'));
ALTER TABLE bot_workflow_runs ADD COLUMN IF NOT EXISTS checkpoint_json jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE bot_workflow_runs ADD COLUMN IF NOT EXISTS pending_node_id text NOT NULL DEFAULT '';
ALTER TABLE bot_workflow_runs ADD COLUMN IF NOT EXISTS workflow_version int NOT NULL DEFAULT 1;
ALTER TABLE bot_workflow_runs ADD COLUMN IF NOT EXISTS resumed_from_run_id text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS bot_workflow_folders (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 parent_id text NOT NULL DEFAULT '',
 position int NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_agent_transfers (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 from_bot_id text NOT NULL,
 to_bot_id text NOT NULL,
 channel_id text NOT NULL DEFAULT '',
 file_name text NOT NULL,
 file_path text NOT NULL,
 size_bytes bigint NOT NULL DEFAULT 0,
 sha256 text NOT NULL DEFAULT '',
 note text NOT NULL DEFAULT '',
 status text NOT NULL DEFAULT 'delivered',
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

ALTER TABLE bot_groups ADD COLUMN IF NOT EXISTS leader_bot_id text NOT NULL DEFAULT '';
ALTER TABLE bot_groups ADD COLUMN IF NOT EXISTS delegation_policy jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE bot_groups ADD COLUMN IF NOT EXISTS remote_server_url text NOT NULL DEFAULT '';

-- Stage 4: QR Pairing, Host Manager, Push Notifications & WebRTC Signaling
CREATE TABLE IF NOT EXISTS bot_pairing_invites (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 code text NOT NULL UNIQUE,
 kind text NOT NULL CHECK(kind IN ('runner','mobile','extension','cross_server')),
 label text NOT NULL DEFAULT '',
 token_hash text NOT NULL DEFAULT '',
 permissions jsonb NOT NULL DEFAULT '[]'::jsonb,
 expires_at timestamptz NOT NULL,
 claimed_at timestamptz,
 claimed_by text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_pairing_invites_lookup ON bot_pairing_invites(workspace_id,kind,expires_at DESC);

CREATE TABLE IF NOT EXISTS bot_host_servers (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 base_url text NOT NULL,
 auth_token_encrypted bytea NOT NULL DEFAULT ''::bytea,
 status text NOT NULL DEFAULT 'unknown',
 version text NOT NULL DEFAULT '',
 capabilities jsonb NOT NULL DEFAULT '{}'::jsonb,
 last_health_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_push_devices (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 platform text NOT NULL CHECK(platform IN ('ios','android','web')),
 device_token text NOT NULL,
 device_name text NOT NULL DEFAULT '',
 live_activity_token text NOT NULL DEFAULT '',
 enabled boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_webrtc_signals (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 session_id text NOT NULL,
 seq bigserial NOT NULL,
 sender_role text NOT NULL,
 signal_type text NOT NULL,
 payload jsonb NOT NULL DEFAULT '{}'::jsonb,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,session_id,seq)
);

-- Stage 5: Conversation Branching, Shared Tables, Media Assets & Workspace i18n/Storage Settings
CREATE TABLE IF NOT EXISTS bot_message_branches (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 channel_id text NOT NULL,
 parent_thread_id text NOT NULL,
 branch_thread_id text NOT NULL,
 fork_message_id text NOT NULL,
 title text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_shared_tables (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 description text NOT NULL DEFAULT '',
 schema_json jsonb NOT NULL DEFAULT '[]'::jsonb,
 rows_json jsonb NOT NULL DEFAULT '[]'::jsonb,
 owner_bot_id text NOT NULL DEFAULT '',
 shared_with jsonb NOT NULL DEFAULT '[]'::jsonb,
 revision int NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_media_assets (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 bot_id text NOT NULL DEFAULT '',
 kind text NOT NULL CHECK(kind IN ('image','video','audio','transcript')),
 prompt text NOT NULL DEFAULT '',
 mime_type text NOT NULL DEFAULT '',
 storage_path text NOT NULL DEFAULT '',
 size_bytes bigint NOT NULL DEFAULT 0,
 metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

ALTER TABLE bot_workspace_settings ADD COLUMN IF NOT EXISTS locale text NOT NULL DEFAULT 'pt-BR';
ALTER TABLE bot_workspace_settings ADD COLUMN IF NOT EXISTS storage_quota_mb int NOT NULL DEFAULT 2048;
ALTER TABLE bot_workspace_settings ADD COLUMN IF NOT EXISTS retention_days int NOT NULL DEFAULT 90;
ALTER TABLE bot_workspace_settings ADD COLUMN IF NOT EXISTS theme_dir text NOT NULL DEFAULT '';

-- Stage 6: Managed SaaS, Billing/Credits, Hosted Servers, Smart AI Router, Data Global RAG
CREATE TABLE IF NOT EXISTS bot_saas_plans (
 id text PRIMARY KEY,
 name text NOT NULL,
 monthly_price_cents int NOT NULL DEFAULT 0,
 included_credits bigint NOT NULL DEFAULT 0,
 max_bots int NOT NULL DEFAULT 5,
 max_hosted_servers int NOT NULL DEFAULT 0,
 max_storage_mb int NOT NULL DEFAULT 1024,
 features jsonb NOT NULL DEFAULT '{}'::jsonb
);

INSERT INTO bot_saas_plans(id,name,monthly_price_cents,included_credits,max_bots,max_hosted_servers,max_storage_mb,features) VALUES
 ('free','Starter Free',0,10000,5,0,1024,'{"local_models":true,"community_marketplace":true}'),
 ('pro','Ciatto Pro',4900,250000,25,2,10240,'{"hosted_agents_24_7":true,"smart_ai_router":true,"remote_desktop":true}'),
 ('team','Ciatto Team',14900,1000000,100,8,51200,'{"shared_channels":true,"ciatto_ops":true,"data_global_rag":true,"creator_payouts":true}'),
 ('enterprise','Ciatto Enterprise',49900,5000000,1000,50,256000,'{"sso":true,"audit_verification":true,"dedicated_sandbox":true,"sla":true}')
ON CONFLICT(id) DO NOTHING;

CREATE TABLE IF NOT EXISTS bot_workspace_subscriptions (
 workspace_id text PRIMARY KEY REFERENCES bot_workspaces(id),
 plan_id text NOT NULL DEFAULT 'free',
 status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','trialing','past_due','cancelled')),
 credits_balance bigint NOT NULL DEFAULT 10000,
 credits_used_month bigint NOT NULL DEFAULT 0,
 billing_email text NOT NULL DEFAULT '',
 stripe_customer_ref text NOT NULL DEFAULT '',
 renews_at timestamptz,
 updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS bot_credit_ledger (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 delta bigint NOT NULL,
 balance_after bigint NOT NULL,
 kind text NOT NULL CHECK(kind IN ('grant','usage','purchase','creator_payout','refund')),
 reference_id text NOT NULL DEFAULT '',
 description text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_credit_ledger_lookup ON bot_credit_ledger(workspace_id,created_at DESC);

CREATE TABLE IF NOT EXISTS bot_hosted_servers (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL,
 region text NOT NULL DEFAULT 'sa-east-1',
 plan_tier text NOT NULL DEFAULT 'standard',
 status text NOT NULL DEFAULT 'provisioning' CHECK(status IN ('provisioning','running','stopped','terminating','terminated')),
 endpoint_url text NOT NULL DEFAULT '',
 cpu_cores int NOT NULL DEFAULT 2,
 memory_mb int NOT NULL DEFAULT 4096,
 monthly_cost_cents int NOT NULL DEFAULT 2900,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_ai_routing_policies (
 workspace_id text PRIMARY KEY REFERENCES bot_workspaces(id),
 strategy text NOT NULL DEFAULT 'balanced' CHECK(strategy IN ('balanced','lowest_cost','highest_quality','latency','enterprise_strict')),
 max_cost_per_turn_usd double precision NOT NULL DEFAULT 0.25,
 allowed_providers jsonb NOT NULL DEFAULT '[]'::jsonb,
 fallback_chain jsonb NOT NULL DEFAULT '[]'::jsonb,
 updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS bot_knowledge_docs (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 collection text NOT NULL DEFAULT 'general',
 title text NOT NULL,
 content text NOT NULL,
 tags jsonb NOT NULL DEFAULT '[]'::jsonb,
 retention_until timestamptz,
 eval_score double precision NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_knowledge_docs_lookup ON bot_knowledge_docs(workspace_id,collection,updated_at DESC);
ALTER TABLE bot_knowledge_docs ADD COLUMN IF NOT EXISTS import_key text;
ALTER TABLE bot_knowledge_docs ADD COLUMN IF NOT EXISTS import_fingerprint text;
CREATE UNIQUE INDEX IF NOT EXISTS bot_knowledge_docs_import_key ON bot_knowledge_docs(workspace_id,import_key) WHERE import_key IS NOT NULL;
ALTER TABLE bot_knowledge_docs ADD COLUMN IF NOT EXISTS bot_id text;
DO $$ BEGIN
 IF NOT EXISTS(SELECT 1 FROM pg_constraint WHERE conname='bot_knowledge_docs_bot_scope_fk' AND conrelid='bot_knowledge_docs'::regclass) THEN
 ALTER TABLE bot_knowledge_docs ADD CONSTRAINT bot_knowledge_docs_bot_scope_fk FOREIGN KEY(workspace_id,bot_id) REFERENCES bots(workspace_id,id) ON DELETE CASCADE;
 END IF;
END $$;
CREATE INDEX IF NOT EXISTS bot_knowledge_docs_scope ON bot_knowledge_docs(workspace_id,bot_id,collection);
CREATE INDEX IF NOT EXISTS bot_knowledge_docs_lexical_gin ON bot_knowledge_docs USING GIN ((setweight(to_tsvector('simple'::regconfig,title),'A') || setweight(to_tsvector('simple'::regconfig,tags::text),'B') || setweight(to_tsvector('simple'::regconfig,content),'C')));



ALTER TABLE bot_knowledge_docs ADD COLUMN IF NOT EXISTS revision integer NOT NULL DEFAULT 1 CHECK (revision >= 1);

CREATE TABLE IF NOT EXISTS bot_knowledge_doc_versions (
 workspace_id text NOT NULL,
 doc_id text NOT NULL,
 revision integer NOT NULL CHECK (revision >= 1),
 collection text NOT NULL,
 title text NOT NULL,
 content text NOT NULL,
 tags jsonb NOT NULL,
 retention_until timestamptz,
 saved_at timestamptz NOT NULL,
 replaced_by text NOT NULL,
 replaced_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,doc_id,revision),
 FOREIGN KEY(workspace_id,doc_id) REFERENCES bot_knowledge_docs(workspace_id,id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS bot_marketplace_payouts (
 id text PRIMARY KEY,
 creator_subject text NOT NULL,
 listing_id text NOT NULL,
 buyer_workspace_id text NOT NULL,
 gross_cents int NOT NULL DEFAULT 0,
 creator_cents int NOT NULL DEFAULT 0,
 platform_cents int NOT NULL DEFAULT 0,
 status text NOT NULL DEFAULT 'recorded',
 created_at timestamptz NOT NULL DEFAULT now()
);

-- v3.0 Hardening: Tamper-Evident Chained Audit, Hybrid Semantic RAG Chunks, Decentralized Peer DAGs, Idempotent Billing Events & Resumable Remote Sessions
ALTER TABLE bot_audit ADD COLUMN IF NOT EXISTS prev_hash text NOT NULL DEFAULT '';
ALTER TABLE bot_audit ADD COLUMN IF NOT EXISTS entry_hash text NOT NULL DEFAULT '';
ALTER TABLE bot_audit ADD COLUMN IF NOT EXISTS anchor_hmac text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS bot_audit_anchors (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 up_to_seq bigint NOT NULL,
 chain_digest text NOT NULL,
 anchor_hmac text NOT NULL,
 external_ref text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id)
);

CREATE TABLE IF NOT EXISTS bot_knowledge_chunks (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 doc_id text NOT NULL,
 chunk_index int NOT NULL,
 heading text NOT NULL DEFAULT '',
 content text NOT NULL,
 token_count int NOT NULL DEFAULT 0,
 embedding_json jsonb NOT NULL DEFAULT '[]'::jsonb,
 embedding_model text NOT NULL DEFAULT 'local-trigram-128',
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,doc_id,chunk_index)
);
CREATE INDEX IF NOT EXISTS bot_knowledge_chunks_ws ON bot_knowledge_chunks(workspace_id,doc_id);
ALTER TABLE bot_knowledge_chunks ADD COLUMN IF NOT EXISTS document_revision integer;
DO $$ BEGIN
 IF NOT EXISTS(SELECT 1 FROM pg_constraint WHERE conname='bot_knowledge_chunks_doc_fk' AND conrelid='bot_knowledge_chunks'::regclass) THEN
 ALTER TABLE bot_knowledge_chunks ADD CONSTRAINT bot_knowledge_chunks_doc_fk FOREIGN KEY(workspace_id,doc_id) REFERENCES bot_knowledge_docs(workspace_id,id) ON DELETE CASCADE NOT VALID;
 END IF;
END $$;
CREATE INDEX IF NOT EXISTS bot_knowledge_chunks_neural ON bot_knowledge_chunks(workspace_id,embedding_model,doc_id,document_revision) WHERE document_revision IS NOT NULL;


CREATE TABLE IF NOT EXISTS bot_peer_delegations (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 root_id text NOT NULL,
 channel_id text NOT NULL,
 from_bot_id text NOT NULL,
 to_bot_id text NOT NULL,
 task_id text NOT NULL DEFAULT '',
 objective text NOT NULL,
 idempotency_key text NOT NULL,
 depends_on jsonb NOT NULL DEFAULT '[]'::jsonb,
 status text NOT NULL DEFAULT 'queued' CHECK(status IN ('waiting_deps','queued','running','reviewing','completed','failed','cancelled')),
 result_summary text NOT NULL DEFAULT '',
 review_status text NOT NULL DEFAULT 'none' CHECK(review_status IN ('none','pending','approved','changes_requested')),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id),
 UNIQUE(workspace_id,root_id,idempotency_key)
);

CREATE TABLE IF NOT EXISTS bot_billing_events (
 event_id text PRIMARY KEY,
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 kind text NOT NULL,
 payload jsonb NOT NULL DEFAULT '{}'::jsonb,
 processed_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS bot_remote_sessions (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 session_id text NOT NULL,
 runner_id text NOT NULL DEFAULT '',
 resume_token_hash text NOT NULL DEFAULT '',
 state text NOT NULL DEFAULT 'connecting' CHECK(state IN ('connecting','connected','reconnecting','closed')),
 last_heartbeat_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,session_id)
);

-- Training dataset preparation: explicit reviewed samples, immutable versions.
CREATE TABLE IF NOT EXISTS bot_training_datasets (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 name text NOT NULL CHECK(name ~ '^[a-z0-9][a-z0-9_-]{1,63}$'),
 version integer NOT NULL CHECK(version BETWEEN 1 AND 1000000),
 format text NOT NULL CHECK(format='ciatto-ai-v1'),
 sha256 text NOT NULL CHECK(sha256 ~ '^[a-f0-9]{64}$'),
 example_count integer NOT NULL CHECK(example_count BETWEEN 1 AND 256),
 byte_size integer NOT NULL CHECK(byte_size BETWEEN 1 AND 98304),
 review_complete boolean NOT NULL,
 created_by text NOT NULL CHECK(created_by<>''),
 created_at timestamptz NOT NULL DEFAULT now(),
 revoked_at timestamptz,
 revoked_by text NOT NULL DEFAULT '',
 PRIMARY KEY(workspace_id,id),
 UNIQUE(workspace_id,name,version),
 CHECK((revoked_at IS NULL)=(revoked_by=''))
);
CREATE INDEX IF NOT EXISTS bot_training_datasets_recent ON bot_training_datasets(workspace_id,created_at DESC,id);

CREATE TABLE IF NOT EXISTS bot_training_examples (
 workspace_id text NOT NULL,
 dataset_id text NOT NULL,
 id text NOT NULL CHECK(char_length(id) BETWEEN 1 AND 120),
 payload jsonb NOT NULL CHECK(jsonb_typeof(payload)='object' AND payload ? 'id' AND jsonb_typeof(payload->'id')='string' AND payload->>'id'=id AND octet_length(payload::text)<=131072),
 sha256 text NOT NULL CHECK(sha256 ~ '^[a-f0-9]{64}$'),
 PRIMARY KEY(workspace_id,dataset_id,id),
 FOREIGN KEY(workspace_id,dataset_id) REFERENCES bot_training_datasets(workspace_id,id) ON DELETE RESTRICT
);

-- Durable, workspace-scoped local MLX training jobs executed by an existing paired runner.
CREATE TABLE IF NOT EXISTS bot_training_jobs (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 dataset_id text NOT NULL,
 dataset_sha256 text NOT NULL CHECK(dataset_sha256 ~ '^[a-f0-9]{64}$'),
 bot_id text NOT NULL DEFAULT '',
 runner_id text NOT NULL,
 request_key text NOT NULL CHECK(char_length(request_key) BETWEEN 8 AND 160),
 status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running','succeeded','failed','cancelled')),
 iterations integer NOT NULL CHECK(iterations BETWEEN 1 AND 2000),
 layers integer NOT NULL CHECK(layers BETWEEN 1 AND 16),
 max_seq_length integer NOT NULL CHECK(max_seq_length BETWEEN 128 AND 2048),
 attempts integer NOT NULL DEFAULT 0 CHECK(attempts BETWEEN 0 AND 3),
 adapter_sha256 text NOT NULL DEFAULT '' CHECK(adapter_sha256='' OR adapter_sha256 ~ '^[a-f0-9]{64}$'),
 model_revision text NOT NULL DEFAULT '' CHECK(model_revision='' OR model_revision ~ '^[a-f0-9]{40}$'),
 duration_ms bigint NOT NULL DEFAULT 0 CHECK(duration_ms>=0 AND duration_ms<=3900000),
 cost_nanos_usd bigint NOT NULL DEFAULT 0 CHECK(cost_nanos_usd>=0),
 error_code text NOT NULL DEFAULT '' CHECK(char_length(error_code)<=80),
 created_by text NOT NULL CHECK(created_by<>''),
 created_at timestamptz NOT NULL DEFAULT now(),
 started_at timestamptz,
 finished_at timestamptz,
 PRIMARY KEY(workspace_id,id),
 UNIQUE(workspace_id,request_key),
 FOREIGN KEY(workspace_id,dataset_id) REFERENCES bot_training_datasets(workspace_id,id) ON DELETE RESTRICT,
 FOREIGN KEY(workspace_id,runner_id) REFERENCES bot_runners(workspace_id,id) ON DELETE RESTRICT,
 CHECK((status IN ('succeeded','failed','cancelled'))=(finished_at IS NOT NULL)),
 CHECK(status<>'succeeded' OR (adapter_sha256<>'' AND model_revision<>''))
);
CREATE INDEX IF NOT EXISTS bot_training_jobs_queue ON bot_training_jobs(status,created_at) WHERE status IN ('queued','running');
CREATE INDEX IF NOT EXISTS bot_training_jobs_workspace_recent ON bot_training_jobs(workspace_id,created_at DESC,id);

CREATE TABLE IF NOT EXISTS bot_training_deployments (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id), id text NOT NULL,
 training_job_id text NOT NULL, bot_id text NOT NULL, runner_id text NOT NULL,
 provider_account_id text NOT NULL,
 endpoint_url text NOT NULL CHECK(endpoint_url='http://127.0.0.1:18081/v1'),
 model_id text NOT NULL CHECK(model_id ~ '^ciatto-mlx/train_[A-Za-z0-9_-]+$'),
 base_bot_revision bigint NOT NULL CHECK(base_bot_revision>0),
 previous_provider_id text NOT NULL, previous_provider_account_id text NOT NULL,
 previous_model_id text NOT NULL, previous_runner_id text NOT NULL DEFAULT '',
 status text NOT NULL DEFAULT 'activating' CHECK(status IN ('activating','active','rolled_back','failed')),
 error_code text NOT NULL DEFAULT '' CHECK(char_length(error_code)<=80),
 created_by text NOT NULL CHECK(created_by<>''), created_at timestamptz NOT NULL DEFAULT now(),
 activated_at timestamptz, rolled_back_at timestamptz,
 PRIMARY KEY(workspace_id,id), UNIQUE(workspace_id,provider_account_id),
 FOREIGN KEY(workspace_id,training_job_id) REFERENCES bot_training_jobs(workspace_id,id) ON DELETE RESTRICT,
 FOREIGN KEY(workspace_id,bot_id) REFERENCES bots(workspace_id,id) ON DELETE RESTRICT,
 FOREIGN KEY(workspace_id,runner_id) REFERENCES bot_runners(workspace_id,id) ON DELETE RESTRICT,
 CHECK(status<>'active' OR activated_at IS NOT NULL), CHECK(status<>'rolled_back' OR rolled_back_at IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS bot_training_deployments_one_bot ON bot_training_deployments(workspace_id,bot_id) WHERE status IN ('activating','active');
CREATE UNIQUE INDEX IF NOT EXISTS bot_training_deployments_one_runner ON bot_training_deployments(workspace_id,runner_id) WHERE status IN ('activating','active');
CREATE INDEX IF NOT EXISTS bot_training_deployments_recent ON bot_training_deployments(workspace_id,created_at DESC,id);

CREATE TABLE IF NOT EXISTS bot_team_applies (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL,
 manifest_sha256 text NOT NULL,
 idempotency_key text NOT NULL,
 receipt_sha256 text NOT NULL,
 result jsonb NOT NULL,
 applied_by text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,id),
 UNIQUE(workspace_id,idempotency_key)
);
CREATE INDEX IF NOT EXISTS bot_team_applies_manifest ON bot_team_applies(workspace_id,manifest_sha256,created_at DESC);

-- Private MLX holdout evaluation receipt.
ALTER TABLE bot_training_jobs ADD COLUMN IF NOT EXISTS evaluation jsonb CHECK(evaluation IS NULL OR (jsonb_typeof(evaluation)='object' AND octet_length(evaluation::text)<=2048));

-- Opt-in protected import keys for reviewed-procedure versions.
-- A key is a lifecycle identity, NOT evidence of approval or authorization.
DO $$
BEGIN
 IF current_setting('server_version_num')::integer NOT BETWEEN 190000 AND 199999 THEN
  RAISE EXCEPTION 'CIATTO requires PostgreSQL 19.x' USING ERRCODE='0A000';
 END IF;
END $$;
CREATE TABLE IF NOT EXISTS public.bot_knowledge_learning_keys (
 workspace_id text NOT NULL REFERENCES public.bot_workspaces(id) ON DELETE CASCADE,
 import_key text NOT NULL CHECK(import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$'),
 doc_id text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 revoked_at timestamptz,
 PRIMARY KEY(workspace_id,import_key)
);
REVOKE ALL ON TABLE public.bot_knowledge_learning_keys FROM PUBLIC;
CREATE OR REPLACE FUNCTION public.bot_knowledge_learning_key_guard()
RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  IF COALESCE(NEW.import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$',false) THEN
   IF NEW.import_fingerprint IS NULL OR NEW.import_fingerprint !~ '^[0-9a-f]{64}$' OR NEW.revision<>1 THEN
    RAISE EXCEPTION 'invalid protected import' USING ERRCODE='CL002';
   END IF;
   INSERT INTO public.bot_knowledge_learning_keys(workspace_id,import_key,doc_id)
   VALUES(NEW.workspace_id,NEW.import_key,NEW.id) ON CONFLICT DO NOTHING;
   IF NOT FOUND THEN RAISE EXCEPTION 'protected import key already used' USING ERRCODE='CL001'; END IF;
  END IF;
  RETURN NEW;
 ELSIF TG_OP='UPDATE' THEN
  IF COALESCE(OLD.import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$',false)
   OR COALESCE(NEW.import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$',false) THEN
   IF ROW(OLD.workspace_id,OLD.id,OLD.import_key,OLD.import_fingerprint,OLD.collection,OLD.title,OLD.content,OLD.tags,OLD.retention_until,OLD.bot_id,OLD.revision)
    IS DISTINCT FROM ROW(NEW.workspace_id,NEW.id,NEW.import_key,NEW.import_fingerprint,NEW.collection,NEW.title,NEW.content,NEW.tags,NEW.retention_until,NEW.bot_id,NEW.revision) THEN
    RAISE EXCEPTION 'protected knowledge version is immutable' USING ERRCODE='CL002';
   END IF;
  END IF;
  RETURN NEW;
 ELSIF TG_OP='DELETE' THEN
  IF COALESCE(OLD.import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$',false) THEN
   UPDATE public.bot_knowledge_learning_keys SET revoked_at=clock_timestamp()
   WHERE workspace_id=OLD.workspace_id AND import_key=OLD.import_key AND doc_id=OLD.id AND revoked_at IS NULL;
   IF NOT FOUND THEN RAISE EXCEPTION 'protected knowledge lifecycle mismatch' USING ERRCODE='CL002'; END IF;
  END IF;
  RETURN OLD;
 END IF;
 RAISE EXCEPTION 'unsupported protected knowledge lifecycle' USING ERRCODE='CL002';
END $$;
REVOKE ALL ON FUNCTION public.bot_knowledge_learning_key_guard() FROM PUBLIC;
-- DDL acquires the table lock before checking for any preexisting collision.
-- Do not silently reclassify existing user keys into the reserved namespace.
DROP TRIGGER IF EXISTS bot_knowledge_learning_insert ON public.bot_knowledge_docs;
CREATE TRIGGER bot_knowledge_learning_insert AFTER INSERT ON public.bot_knowledge_docs
 FOR EACH ROW EXECUTE FUNCTION public.bot_knowledge_learning_key_guard();
DROP TRIGGER IF EXISTS bot_knowledge_learning_update ON public.bot_knowledge_docs;
CREATE TRIGGER bot_knowledge_learning_update BEFORE UPDATE OF workspace_id,id,import_key,import_fingerprint,collection,title,content,tags,retention_until,bot_id,revision ON public.bot_knowledge_docs
 FOR EACH ROW EXECUTE FUNCTION public.bot_knowledge_learning_key_guard();
DROP TRIGGER IF EXISTS bot_knowledge_learning_delete ON public.bot_knowledge_docs;
CREATE TRIGGER bot_knowledge_learning_delete AFTER DELETE ON public.bot_knowledge_docs
 FOR EACH ROW EXECUTE FUNCTION public.bot_knowledge_learning_key_guard();
DO $$
BEGIN
 IF EXISTS (
  SELECT 1 FROM public.bot_knowledge_docs d
  WHERE d.import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$'
  AND NOT EXISTS(SELECT 1 FROM public.bot_knowledge_learning_keys k WHERE k.workspace_id=d.workspace_id AND k.import_key=d.import_key AND k.doc_id=d.id AND k.revoked_at IS NULL)
 ) THEN RAISE EXCEPTION 'preexisting protected key requires explicit review' USING ERRCODE='CL002'; END IF;
END $$;

-- Bound lifetime reservations without deleting revocations.
ALTER TABLE public.bot_knowledge_learning_keys ADD COLUMN IF NOT EXISTS lifetime_slot integer;
-- Migration-only backfill; abort atomically if a workspace exceeds the cap.
WITH numbered AS (
 SELECT workspace_id,import_key,row_number() OVER(PARTITION BY workspace_id ORDER BY created_at,import_key)::integer AS slot
 FROM public.bot_knowledge_learning_keys
)
UPDATE public.bot_knowledge_learning_keys k SET lifetime_slot=n.slot
FROM numbered n WHERE k.workspace_id=n.workspace_id AND k.import_key=n.import_key AND k.lifetime_slot IS NULL;
ALTER TABLE public.bot_knowledge_learning_keys ALTER COLUMN lifetime_slot SET NOT NULL;
DO $$
BEGIN
 IF NOT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='public.bot_knowledge_learning_keys'::regclass AND conname='bot_knowledge_learning_lifetime_bound') THEN
  ALTER TABLE public.bot_knowledge_learning_keys ADD CONSTRAINT bot_knowledge_learning_lifetime_bound
  CHECK(lifetime_slot BETWEEN 1 AND 4096 AND octet_length(workspace_id) BETWEEN 1 AND 256 AND octet_length(doc_id) BETWEEN 1 AND 128);
 END IF;
END $$;
CREATE UNIQUE INDEX IF NOT EXISTS bot_knowledge_learning_lifetime_slot ON public.bot_knowledge_learning_keys(workspace_id,lifetime_slot);
CREATE OR REPLACE FUNCTION public.bot_knowledge_learning_assign_slot()
RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
 -- Only the migration-owned lifecycle guard can insert here. A unique
 -- bounded slot is the hard cap even under competing transaction snapshots.
 PERFORM pg_advisory_xact_lock(hashtextextended(NEW.workspace_id,71429031027));
 IF EXISTS(SELECT 1 FROM public.bot_knowledge_learning_keys k WHERE k.workspace_id=NEW.workspace_id AND k.import_key=NEW.import_key) THEN
  RAISE EXCEPTION 'protected import key already used' USING ERRCODE='CL001';
 END IF;
 SELECT COALESCE(max(k.lifetime_slot),0)+1 INTO NEW.lifetime_slot FROM public.bot_knowledge_learning_keys k WHERE k.workspace_id=NEW.workspace_id;
 IF NEW.lifetime_slot>4096 THEN
  RAISE EXCEPTION 'protected knowledge lifetime capacity reached' USING ERRCODE='CL003';
 END IF;
 RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION public.bot_knowledge_learning_assign_slot() FROM PUBLIC;
DROP TRIGGER IF EXISTS bot_knowledge_learning_slot ON public.bot_knowledge_learning_keys;
CREATE TRIGGER bot_knowledge_learning_slot BEFORE INSERT ON public.bot_knowledge_learning_keys
 FOR EACH ROW EXECUTE FUNCTION public.bot_knowledge_learning_assign_slot();

-- Exact protected-key lifecycle readback for the authenticated application.
-- This is NOT a review/approval assertion and returns no document content.
CREATE OR REPLACE FUNCTION public.bot_knowledge_learning_lookup(p_workspace text,p_key text)
RETURNS jsonb LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE k public.bot_knowledge_learning_keys%ROWTYPE; d public.bot_knowledge_docs%ROWTYPE;
BEGIN
 IF p_workspace IS NULL OR octet_length(p_workspace) NOT BETWEEN 1 AND 256 OR p_key IS NULL OR p_key !~ '^ciatto_learning_v1_[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid protected key lookup' USING ERRCODE='22023';
 END IF;
 SELECT * INTO k FROM public.bot_knowledge_learning_keys WHERE workspace_id=p_workspace AND import_key=p_key;
 IF NOT FOUND THEN RETURN jsonb_build_object('key',p_key,'status','absent'); END IF;
 IF k.revoked_at IS NOT NULL THEN RETURN jsonb_build_object('key',p_key,'status','revoked'); END IF;
 SELECT * INTO d FROM public.bot_knowledge_docs WHERE workspace_id=p_workspace AND id=k.doc_id AND import_key=p_key;
 IF NOT FOUND OR d.revision<>1 OR d.import_fingerprint IS NULL OR d.import_fingerprint !~ '^[a-f0-9]{64}$' THEN
  RAISE EXCEPTION 'protected key lifecycle inconsistent' USING ERRCODE='CL002';
 END IF;
 IF d.retention_until IS NOT NULL AND d.retention_until<=statement_timestamp() THEN
  RETURN jsonb_build_object('key',p_key,'status','expired');
 END IF;
 RETURN jsonb_build_object('key',p_key,'status','active','document_id',d.id,'bot_id',coalesce(d.bot_id,''),'revision',d.revision,
  'collection',d.collection,'import_fingerprint',d.import_fingerprint,'title_sha256',encode(sha256(convert_to(d.title,'UTF8')),'hex'),
  'content_sha256',encode(sha256(convert_to(d.content,'UTF8')),'hex'),'retention_until',d.retention_until);
END $$;
REVOKE ALL ON FUNCTION public.bot_knowledge_learning_lookup(text,text) FROM PUBLIC;

-- Compact Nano artifacts only. A version belongs to the workspace that admitted the job.
CREATE TABLE IF NOT EXISTS bot_nano_jobs (
 workspace_id text NOT NULL REFERENCES bot_workspaces(id),
 id text NOT NULL, runner_id text NOT NULL, request_key text NOT NULL,
 created_by text NOT NULL, assignment jsonb NOT NULL,
 status text NOT NULL CHECK(status IN ('queued','running','failed','succeeded')),
 created_at timestamptz NOT NULL DEFAULT now(), started_at timestamptz, finished_at timestamptz,
 result jsonb, model bytea CHECK(octet_length(model) BETWEEN 41 AND 350028),
 PRIMARY KEY(workspace_id,id), UNIQUE(workspace_id,request_key),
 FOREIGN KEY(workspace_id,runner_id) REFERENCES bot_runners(workspace_id,id),
 CHECK((status='succeeded')=(result IS NOT NULL AND model IS NOT NULL)),
 CHECK((status IN ('succeeded','failed'))=(finished_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS bot_nano_queue ON bot_nano_jobs(created_at) WHERE status IN ('queued','running');
CREATE TABLE IF NOT EXISTS bot_nano_versions (
 revision bigserial PRIMARY KEY, workspace_id text NOT NULL, job_id text NOT NULL,
 action text NOT NULL CHECK(action IN ('promote','rollback')),
 created_by text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(workspace_id,job_id) REFERENCES bot_nano_jobs(workspace_id,id)
);
CREATE INDEX IF NOT EXISTS bot_nano_history ON bot_nano_versions(workspace_id,revision DESC);
