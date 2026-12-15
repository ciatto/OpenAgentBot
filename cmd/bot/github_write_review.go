package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ciatto/OpenAgentBot/internal/workflows"
)

// Owner-facing review binds the exact workflow revision, signed input and
// node content to a request hash. The browser never supplies permissions.
type githubWriteReview struct {
	Action          string `json:"action"`
	Repository      string `json:"repository"`
	TargetNumber    int    `json:"target_number,omitempty"`
	Title           string `json:"title,omitempty"`
	Body            string `json:"body"`
	ReceiptMarker   string `json:"receipt_marker"`
	RequestHash     string `json:"request_hash"`
	WorkflowVersion int    `json:"workflow_version"`
}

func (a *application) workflowGithubWriteReview(ctx context.Context, ws, wfID, runID, pendingNode string) (*githubWriteReview, error) {
	var runStatus, runPending, source string
	var runVersion, currentVersion int
	var nodesRaw, edgesRaw, configRaw, inputRaw json.RawMessage
	err := a.db.pool.QueryRow(ctx, `
SELECT r.status,r.pending_node_id,r.trigger_source,r.workflow_version,
w.current_version,w.nodes,w.edges,w.github_config,r.input_json
FROM bot_workflow_runs r JOIN bot_workflows w
ON r.workspace_id=w.workspace_id AND r.workflow_id=w.id
WHERE r.workspace_id=$1 AND r.workflow_id=$2 AND r.id=$3`, ws, wfID, runID).
		Scan(&runStatus, &runPending, &source, &runVersion, &currentVersion, &nodesRaw, &edgesRaw, &configRaw, &inputRaw)
	if err != nil {
		return nil, errors.New("GITHUB_REVIEW_UNAVAILABLE")
	}
	if runStatus != "awaiting_approval" || runPending != pendingNode || pendingNode == "" {
		return nil, errors.New("GITHUB_REVIEW_NOT_PENDING")
	}
	if runVersion != currentVersion {
		return nil, errors.New("GITHUB_REVIEW_STALE_VERSION")
	}
	var nodes []workflows.Node
	var edges []workflows.Edge
	var cfg githubWorkflowConfig
	var input map[string]any
	if json.Unmarshal(nodesRaw, &nodes) != nil || json.Unmarshal(edgesRaw, &edges) != nil ||
		json.Unmarshal(configRaw, &cfg) != nil || json.Unmarshal(inputRaw, &input) != nil {
		return nil, errors.New("GITHUB_REVIEW_INVALID")
	}
	isApproval := false
	nodesByID := map[string]workflows.Node{}
	for _, node := range nodes {
		nodesByID[node.ID] = node
		if node.ID == pendingNode && node.Kind == "approval" {
			isApproval = true
		}
	}
	if !isApproval {
		return nil, errors.New("GITHUB_REVIEW_INVALID_APPROVAL")
	}
	var candidate *workflows.Node
	outgoing := 0
	for _, edge := range edges {
		if edge.Source != pendingNode {
			continue
		}
		outgoing++
		node, ok := nodesByID[edge.Target]
		if !ok || node.Kind != "github" {
			continue
		}
		action := stringCfg(node.Config, "action")
		if action != "create_issue" && action != "comment_pr" {
			continue
		}
		if candidate != nil || edge.Condition != "" && edge.Condition != "always" {
			return nil, errors.New("GITHUB_REVIEW_AMBIGUOUS")
		}
		selected := node
		candidate = &selected
	}
	if candidate == nil {
		return nil, nil
	}
	if outgoing != 1 {
		return nil, errors.New("GITHUB_REVIEW_MULTIPLE_PATHS")
	}
	planned, err := githubWorkflowWritePlan(*candidate, input, source, cfg, wfID, runVersion)
	if err != nil {
		return nil, err
	}
	return &githubWriteReview{
		Action: planned.Action, Repository: planned.Repo, TargetNumber: planned.Number,
		Title: planned.Title, Body: planned.Body, RequestHash: planned.RequestHash,
		WorkflowVersion: runVersion, ReceiptMarker: githubWriteMarker(runID, planned.RequestHash),
	}, nil
}
