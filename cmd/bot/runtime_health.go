package main

import "context"

func (a *application) runtimeSchemaReady(ctx context.Context) (bool, error) {
	var ready bool
	err := a.db.pool.QueryRow(ctx, `SELECT
  (SELECT bool_and(to_regclass('public.'||name) IS NOT NULL)
   FROM unnest(ARRAY['bot_workspaces','bots','bot_groups','bot_tasks','bot_events','bot_audit',
     'bot_plugins','bot_action_policies','bot_approvals','bot_action_receipts','bot_ai_runs',
     'bot_response_feedback','bot_schedules','bot_schedule_runs','bot_workspace_members',
     'bot_workspace_invites','bot_provider_accounts','bot_provider_sessions',
     'bot_threads','bot_message_queue','bot_sidebar_folders','bot_channel_reads',
     'bot_runners','bot_workspace_settings','bot_vault_credentials','bot_workflows',
     'bot_workflow_runs','bot_api_tokens','bot_external_channels','bot_external_messages',
     'bot_crm_contacts','bot_crm_interactions',
     'bot_marketplace_listings','bot_marketplace_installs','bot_skill_revisions','bot_skill_packs',
     'bot_provider_runtimes','bot_browser_profiles','bot_browser_recordings','bot_browser_handoffs',
     'bot_workflow_versions','bot_workflow_folders','bot_agent_transfers',
     'bot_pairing_invites','bot_host_servers','bot_push_devices','bot_webrtc_signals',
     'bot_message_branches','bot_shared_tables','bot_media_assets',
     'bot_saas_plans','bot_workspace_subscriptions','bot_credit_ledger','bot_hosted_servers',
     'bot_ai_routing_policies','bot_knowledge_docs','bot_marketplace_payouts',
     'bot_audit_anchors','bot_knowledge_chunks','bot_peer_delegations','bot_billing_events','bot_remote_sessions']) AS name)
  AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid=to_regclass('public.bot_action_receipts')
    AND conname='bot_action_receipts_status_check'
    AND position('executing' in pg_get_constraintdef(oid))>0
    AND position('unknown' in pg_get_constraintdef(oid))>0
    AND position('not_executed' in pg_get_constraintdef(oid))>0)
  AND to_regclass('public.bot_action_receipts_inflight') IS NOT NULL`).Scan(&ready)
	return ready, err
}
