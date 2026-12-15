package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/workflows"
)

type githubWorkflowWriteRequest struct {
	PluginID    string
	Tool        string
	Action      string
	Repo        string
	Number      int
	Title       string
	Body        string
	Arguments   json.RawMessage
	RequestHash string
}

var githubWriteExternalID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

func githubWorkflowWritePlan(node workflows.Node, input map[string]any, source string, cfg githubWorkflowConfig, workflowID string, version int) (githubWorkflowWriteRequest, error) {
	if node.Kind != "github" {
		return githubWorkflowWriteRequest{}, errors.New("GITHUB_WRITE_NODE_REQUIRED")
	}
	action := stringCfg(node.Config, "action")
	if action != "create_issue" && action != "comment_pr" {
		return githubWorkflowWriteRequest{}, errors.New("GITHUB_WRITE_ACTION_NOT_SUPPORTED")
	}
	pluginID := strings.TrimSpace(stringCfg(node.Config, "plugin_id"))
	if pluginID == "" || len(pluginID) > 140 {
		return githubWorkflowWriteRequest{}, errors.New("GITHUB_WRITE_PLUGIN_REQUIRED")
	}
	if len(cfg.Repositories) == 0 {
		return githubWorkflowWriteRequest{}, errors.New("GITHUB_WRITE_ALLOWLIST_REQUIRED")
	}
	repo := strings.TrimSpace(stringCfg(node.Config, "repo"))
	if repo == "same_as_trigger" {
		if !strings.HasPrefix(source, "github:") {
			return githubWorkflowWriteRequest{}, errors.New("GITHUB_SIGNED_TRIGGER_REQUIRED")
		}
		info, ok := input["repository"].(map[string]any)
		if !ok {
			return githubWorkflowWriteRequest{}, errors.New("GITHUB_SIGNED_REPOSITORY_MISSING")
		}
		repo, _ = info["full_name"].(string)
	}
	if !validGitHubReadRepo(repo) {
		return githubWorkflowWriteRequest{}, errors.New("GITHUB_WRITE_REPOSITORY_INVALID")
	}
	if !githubRepositoryAllowed(cfg.Repositories, map[string]any{"repository": map[string]any{"full_name": repo}}) {
		return githubWorkflowWriteRequest{}, errors.New("GITHUB_WRITE_REPOSITORY_DENIED")
	}
	owner, name, _ := strings.Cut(repo, "/")
	req := githubWorkflowWriteRequest{PluginID: pluginID, Repo: repo, Action: action}
	params := map[string]any{"owner": owner, "repo": name, "confirm": true}
	if action == "comment_pr" {
		number, err := githubWorkflowReadNumber(node.Config["pull_number"])
		if err != nil && strings.HasPrefix(source, "github:") {
			if pr, ok := input["pull_request"].(map[string]any); ok {
				number, err = githubWorkflowReadNumber(pr["number"])
			}
		}
		if err != nil {
			return githubWorkflowWriteRequest{}, errors.New("GITHUB_WRITE_PR_NUMBER_REQUIRED")
		}
		body := strings.TrimSpace(stringCfg(node.Config, "message"))
		if len(body) == 0 || len(body) > 8000 {
			return githubWorkflowWriteRequest{}, errors.New("GITHUB_WRITE_COMMENT_INVALID")
		}
		req.Tool = "github.add_issue_comment"
		req.Number = number
		req.Body = body
		params["issue_number"] = number
		params["body"] = body
	} else {
		title := strings.TrimSpace(stringCfg(node.Config, "title"))
		body := strings.TrimSpace(stringCfg(node.Config, "body"))
		if title == "" || len(title) > 200 || len(body) > 16000 {
			return githubWorkflowWriteRequest{}, errors.New("GITHUB_WRITE_ISSUE_INVALID")
		}
		req.Tool = "github.create_issue"
		req.Title = title
		req.Body = body
		params["title"] = title
		params["body"] = body
	}
	args, _ := json.Marshal(map[string]any{"tool": req.Tool, "arguments": params})
	req.Arguments = args
	// The grant binds the workflow revision, node, exact operation/contents and
	// signed delivery identity (if any). All action inputs remain private.
	unique := map[string]any{
		"workflow_id": workflowID, "version": version, "node_id": node.ID,
		"action": req.Action, "plugin_id": pluginID, "repository": req.Repo,
		"target": req.Number, "title": req.Title, "body": req.Body,
	}
	if strings.HasPrefix(source, "github:") {
		delivery, _ := input["_github_delivery"].(string)
		if !validGithubDeliveryID(delivery) {
			return githubWorkflowWriteRequest{}, errors.New("GITHUB_SIGNED_DELIVERY_REQUIRED")
		}
		unique["delivery"] = delivery
	}
	digestSource, _ := json.Marshal(unique)
	digest := sha256.Sum256(digestSource)
	req.RequestHash = hex.EncodeToString(digest[:])
	return req, nil
}

func githubWriteEvidence(raw json.RawMessage, expected githubWorkflowWriteRequest) (string, string, int, error) {
	evidence, err := normalizePluginCallResult(raw)
	if err != nil || evidence.IsError || evidence.Truncated {
		return "", "", 0, errors.New("GITHUB_WRITE_UNVERIFIED: provider result missing, errored or truncated")
	}
	var obj map[string]any
	for _, value := range []string{string(evidence.Structured), evidence.Text} {
		if len(value) > 0 {
			decoder := json.NewDecoder(bytes.NewReader([]byte(value)))
			decoder.UseNumber()
			if decoder.Decode(&obj) != nil || len(obj) == 0 {
				continue
			}
			break
		}
	}
	if nested, ok := obj["data"].(map[string]any); ok {
		obj = nested
	}
	if len(obj) == 0 {
		return "", "", 0, errors.New("GITHUB_WRITE_UNVERIFIED: no external response")
	}
	var externalID string
	switch v := obj["id"].(type) {
	case json.Number:
		externalID = string(v)
	case string:
		externalID = v
	}

	if !githubWriteExternalID.MatchString(externalID) {
		return "", "", 0, errors.New("GITHUB_WRITE_UNVERIFIED: missing external ID")
	}
	externalURL, _ := obj["html_url"].(string)
	uri, err := url.Parse(externalURL)
	if err != nil || uri.Scheme != "https" || uri.Host != "github.com" || uri.User != nil || uri.RawQuery != "" {
		return "", "", 0, errors.New("GITHUB_WRITE_UNVERIFIED: invalid GitHub URL")
	}
	path := strings.TrimSuffix(strings.ToLower(uri.Path), "/")
	base := "/" + strings.ToLower(expected.Repo)
	var number int
	if expected.Action == "create_issue" {
		number, err = githubWorkflowReadNumber(obj["number"])
		if err != nil || path != base+"/issues/"+strconv.Itoa(number) || uri.Fragment != "" {
			return "", "", 0, errors.New("GITHUB_WRITE_UNVERIFIED: created issue mismatch")
		}
	} else {
		number = expected.Number
		validIssuePath := path == base+"/issues/"+strconv.Itoa(number) || path == base+"/pull/"+strconv.Itoa(number)
		if !validIssuePath || uri.Fragment != "issuecomment-"+externalID {
			return "", "", 0, errors.New("GITHUB_WRITE_UNVERIFIED: PR comment URL mismatch")
		}
	}
	return externalID, externalURL, number, nil
}

// Only the workspace owner may bind a concrete GitHub write to an existing
// approval node. Exactly one directly connected GitHub mutation is eligible;
// permissions are still verified by the connector before dispatch.
func (a *application) approveWorkflowGithubWrite(ctx context.Context, who actor, wfID, runID, pendingNode, expectedRequestHash string) error {
	var runStatus, runPending, source string
	var runVersion int
	var inputRaw json.RawMessage
	if err := a.db.pool.QueryRow(ctx, `
SELECT status,pending_node_id,workflow_version,input_json,trigger_source
FROM bot_workflow_runs WHERE workspace_id=$1 AND workflow_id=$2 AND id=$3`,
		who.workspace, wfID, runID).Scan(&runStatus, &runPending, &runVersion, &inputRaw, &source); err != nil {
		return errors.New("WORKFLOW_APPROVAL_NOT_FOUND")
	}
	if runStatus != "awaiting_approval" || pendingNode == "" || pendingNode != runPending {
		return errors.New("WORKFLOW_APPROVAL_NOT_PENDING")
	}
	var version int
	var nodesRaw, edgesRaw, cfgRaw json.RawMessage
	if err := a.db.pool.QueryRow(ctx, `
SELECT current_version,nodes,edges,github_config FROM bot_workflows
WHERE workspace_id=$1 AND id=$2`, who.workspace, wfID).Scan(&version, &nodesRaw, &edgesRaw, &cfgRaw); err != nil {
		return err
	}
	if runVersion != version {
		return errors.New("WORKFLOW_APPROVAL_STALE_VERSION")
	}
	var nodes []workflows.Node
	var edges []workflows.Edge
	var cfg githubWorkflowConfig
	if json.Unmarshal(nodesRaw, &nodes) != nil || json.Unmarshal(edgesRaw, &edges) != nil || json.Unmarshal(cfgRaw, &cfg) != nil {
		return errors.New("WORKFLOW_APPROVAL_CONFIG_INVALID")
	}
	var approved *workflows.Node
	var downstream []*workflows.Node
	for i := range nodes {
		if nodes[i].ID == pendingNode && nodes[i].Kind == "approval" {
			approved = &nodes[i]
		}
	}
	if approved == nil {
		return errors.New("WORKFLOW_APPROVAL_NODE_INVALID")
	}
	for _, edge := range edges {
		if edge.Source != pendingNode {
			continue
		}
		for i := range nodes {
			if nodes[i].ID == edge.Target && nodes[i].Kind == "github" &&
				(stringCfg(nodes[i].Config, "action") == "create_issue" || stringCfg(nodes[i].Config, "action") == "comment_pr") {
				if edge.Condition != "" && edge.Condition != "always" {
					return errors.New("GITHUB_WRITE_APPROVAL_EDGE_INVALID")
				}
				downstream = append(downstream, &nodes[i])
			}
		}
	}
	if len(downstream) == 0 {
		return nil
	}
	if who.role != "owner" {
		return errors.New("GITHUB_WRITE_OWNER_APPROVAL_REQUIRED")
	}
	if len(downstream) != 1 {
		return errors.New("GITHUB_WRITE_ONE_MUTATION_PER_APPROVAL")
	}
	// Prevent a single approval from approving an unknown mixture of paths.
	outgoing := 0
	for _, edge := range edges {
		if edge.Source == pendingNode {
			outgoing++
		}
	}
	if outgoing != 1 {
		return errors.New("GITHUB_WRITE_APPROVAL_BRANCH_AMBIGUOUS")
	}
	var input map[string]any
	if json.Unmarshal(inputRaw, &input) != nil {
		return errors.New("GITHUB_WRITE_ORIGINAL_INPUT_INVALID")
	}
	request, err := githubWorkflowWritePlan(*downstream[0], input, source, cfg, wfID, version)
	if err != nil {
		return err
	}
	// A client must explicitly approve the *exact operation* shown in
	// the owner-facing preview, not just a generic "approve step" button.
	if expectedRequestHash == "" || expectedRequestHash != request.RequestHash {
		return errors.New("GITHUB_WRITE_REVIEW_HASH_REQUIRED")
	}
	// Serialize grants on this workflow, including siblings created by
	// concurrent recovery. A different approval run must never authorize
	// the same write node again within the original execution family.
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var lockedVersion int
	if err = tx.QueryRow(ctx, "SELECT current_version FROM bot_workflows WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, wfID).Scan(&lockedVersion); err != nil {
		return err
	}
	if lockedVersion != version {
		return errors.New("WORKFLOW_APPROVAL_STALE_VERSION")
	}
	var pendingStatus string
	if err = tx.QueryRow(ctx, "SELECT status FROM bot_workflow_runs WHERE workspace_id=$1 AND workflow_id=$2 AND id=$3 FOR UPDATE", who.workspace, wfID, runID).Scan(&pendingStatus); err != nil {
		return err
	}
	if pendingStatus != "awaiting_approval" {
		return errors.New("WORKFLOW_APPROVAL_NOT_PENDING")
	}
	var alreadyApproved bool
	if err = tx.QueryRow(ctx, githubWriteFamilySQL+`
SELECT EXISTS(SELECT 1 FROM bot_workflow_github_writes w JOIN family f ON f.id=w.approval_run_id
WHERE w.workspace_id=$1 AND w.workflow_id=$2 AND w.node_id=$4 AND w.approval_run_id<>$3)`, who.workspace, wfID, runID, downstream[0].ID).Scan(&alreadyApproved); err != nil {
		return err
	}
	if alreadyApproved {
		return errors.New("GITHUB_WRITE_LINEAGE_ALREADY_APPROVED")
	}
	_, err = tx.Exec(ctx, `
INSERT INTO bot_workflow_github_writes(
workspace_id,workflow_id,approval_run_id,node_id,workflow_version,
approver_subject,request_hash,action,repo,target_number,status)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'approved') ON CONFLICT DO NOTHING`,
		who.workspace, wfID, runID, downstream[0].ID, version, who.subject, request.RequestHash,
		request.Action, request.Repo, request.Number)
	if err != nil {
		return err
	}
	var hash, actorID, status string
	var pinnedVersion int
	if err = tx.QueryRow(ctx, `
SELECT request_hash,approver_subject,status,workflow_version FROM bot_workflow_github_writes
WHERE workspace_id=$1 AND workflow_id=$2 AND approval_run_id=$3 AND node_id=$4`,
		who.workspace, wfID, runID, downstream[0].ID).Scan(&hash, &actorID, &status, &pinnedVersion); err != nil {
		return errors.New("GITHUB_WRITE_APPROVAL_NOT_PERSISTED")
	}
	if hash != request.RequestHash || actorID != who.subject || pinnedVersion != version || status != "approved" {
		return errors.New("GITHUB_WRITE_APPROVAL_CONFLICT")
	}
	return tx.Commit(ctx)
}

// The only externally effectful path. An atomic transition from approved to
// executing precedes the MCP call. Any uncertainty stays blocked forever
// until an operator performs provider-side reconciliation.
func (a *application) workflowGithubWriteWithClient(ctx context.Context, ws, wfID, botID, approvalRunID, source string, node workflows.Node, input map[string]any, httpClient *http.Client) (string, error) {
	if approvalRunID == "" {
		return "", errors.New("GITHUB_WRITE_EXPLICIT_APPROVAL_REQUIRED")
	}
	var version int
	var cfgRaw json.RawMessage
	if err := a.db.pool.QueryRow(ctx, "SELECT current_version,github_config FROM bot_workflows WHERE workspace_id=$1 AND id=$2", ws, wfID).Scan(&version, &cfgRaw); err != nil {
		return "", err
	}
	var cfg githubWorkflowConfig
	if json.Unmarshal(cfgRaw, &cfg) != nil {
		return "", errors.New("GITHUB_WRITE_CONFIG_INVALID")
	}
	request, err := githubWorkflowWritePlan(node, input, source, cfg, wfID, version)
	if err != nil {
		return "", err
	}
	if botID == "" {
		return "", errors.New("GITHUB_WRITE_BOT_GRANT_REQUIRED")
	}
	var endpoint string
	if err = a.db.pool.QueryRow(ctx, "SELECT endpoint FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true", ws, request.PluginID).Scan(&endpoint); err != nil || !canonicalCiattoOpsEndpoint(endpoint) {
		return "", errors.New("GITHUB_WRITE_CANONICAL_OPS_REQUIRED")
	}
	tag, err := a.db.pool.Exec(ctx, `
UPDATE bot_workflow_github_writes SET status='executing',updated_at=now()
WHERE workspace_id=$1 AND workflow_id=$2 AND approval_run_id=$3 AND node_id=$4
AND workflow_version=$5 AND request_hash=$6 AND status='approved'`,
		ws, wfID, approvalRunID, node.ID, version, request.RequestHash)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errors.New("GITHUB_WRITE_UNCERTAIN_OR_UNAPPROVED: reconcile external receipt")
	}
	response, callErr := a.callPluginWithClient(ctx, ws, botID, request.PluginID, "ops.invoke", githubWriteDispatchArgs(request, approvalRunID), nil, httpClient)
	recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer recordCancel()
	if callErr != nil {
		_, _ = a.db.pool.Exec(recordCtx, `
UPDATE bot_workflow_github_writes SET status='unknown',updated_at=now()
WHERE workspace_id=$1 AND workflow_id=$2 AND approval_run_id=$3 AND node_id=$4 AND status='executing'`, ws, wfID, approvalRunID, node.ID)
		return "", errors.New("GITHUB_WRITE_OUTCOME_UNKNOWN: reconcile provider before retry")
	}
	id, link, number, evidenceErr := githubWriteEvidence(response, request)
	if evidenceErr != nil {
		_, _ = a.db.pool.Exec(recordCtx, `
UPDATE bot_workflow_github_writes SET status='unknown',updated_at=now()
WHERE workspace_id=$1 AND workflow_id=$2 AND approval_run_id=$3 AND node_id=$4 AND status='executing'`, ws, wfID, approvalRunID, node.ID)
		return "", evidenceErr
	}
	tag, err = a.db.pool.Exec(recordCtx, `
UPDATE bot_workflow_github_writes SET status='succeeded',external_id=$5,external_url=$6,updated_at=now()
WHERE workspace_id=$1 AND workflow_id=$2 AND approval_run_id=$3 AND node_id=$4 AND status='executing'`, ws, wfID, approvalRunID, node.ID, id, link)
	if err != nil || tag.RowsAffected() != 1 {
		return "", errors.New("GITHUB_WRITE_RECEIPT_PERSISTENCE_UNCERTAIN")
	}
	out, _ := json.Marshal(map[string]any{
		"status": "verified_write", "provider_tool": request.Tool, "repository": request.Repo,
		"number": number, "external_id": id, "url": link, "receipt_hash": request.RequestHash,
	})
	return string(out), nil
}

func (a *application) workflowGithubWrite(ctx context.Context, ws, wfID, botID, approvalRunID, source string, node workflows.Node, input map[string]any) (string, error) {
	return a.workflowGithubWriteWithClient(ctx, ws, wfID, botID, approvalRunID, source, node, input, safeHTTP())
}
