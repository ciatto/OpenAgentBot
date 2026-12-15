package main

import (
	"context"
	"net/http"
	"strings"
	"time"
)

const hqProjectionVersion = "ciatto-hq/v1"

type HQAgent struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Nickname  string `json:"nickname"`
	State     string `json:"state"`
	TaskID    string `json:"task_id,omitempty"`
	TaskState string `json:"task_state,omitempty"`
	Objective string `json:"objective,omitempty"`
	SenderID  string `json:"sender_id,omitempty"`
}

type HQAttention struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	BotID     string    `json:"bot_id"`
	TaskID    string    `json:"task_id,omitempty"`
	Title     string    `json:"title"`
	Detail    string    `json:"detail,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type HQSummary struct {
	Agents          int `json:"agents"`
	Working         int `json:"working"`
	Queued          int `json:"queued"`
	WaitingApproval int `json:"waiting_approval"`
	Attention       int `json:"attention"`
}

type HQProjection struct {
	Version     string        `json:"version"`
	GeneratedAt time.Time     `json:"generated_at"`
	Summary     HQSummary     `json:"summary"`
	Agents      []HQAgent     `json:"agents"`
	Attention   []HQAttention `json:"attention"`
}

type hqTaskRow struct {
	ID        string
	BotID     string
	SenderID  string
	Status    string
	Outcome   string
	Objective string
	Summary   string
	CreatedAt time.Time
}

func hqAgentState(botStatus, taskStatus, taskOutcome string) string {
	if botStatus == "paused" {
		return "paused"
	}
	switch taskStatus {
	case "running":
		return "working"
	case "queued", "awaiting_approval":
		return "thinking"
	case "failed", "interrupted":
		return "error"
	}
	switch taskOutcome {
	case "blocked", "partial":
		return "error"
	}
	return "idle"
}

func hqAttentionKind(status, outcome string) string {
	if status == "failed" || status == "interrupted" {
		return "failed"
	}
	switch outcome {
	case "blocked":
		return "blocked"
	case "partial":
		return "partial"
	case "waiting":
		return "waiting"
	default:
		return ""
	}
}

func (a *application) hqProjection(ctx context.Context, ws string, bots []Bot, approvals []Approval) (HQProjection, error) {
	projection := HQProjection{
		Version:     hqProjectionVersion,
		GeneratedAt: time.Now().UTC(),
		Agents:      make([]HQAgent, 0, len(bots)),
		Attention:   make([]HQAttention, 0),
	}
	rows, err := a.db.pool.Query(ctx, `
SELECT id,bot_id,sender_id,status,outcome,input,result_summary,created_at
FROM bot_tasks
WHERE workspace_id=$1
  AND (
    status IN ('queued','running','awaiting_approval')
    OR (
      COALESCE(completed_at,created_at)>now()-interval '24 hours'
      AND (status IN ('failed','interrupted') OR outcome IN ('blocked','partial','waiting'))
    )
  )
ORDER BY
  CASE status WHEN 'running' THEN 0 WHEN 'awaiting_approval' THEN 1 WHEN 'queued' THEN 2 ELSE 3 END,
  created_at DESC
LIMIT 100
`, ws)
	if err != nil {
		return projection, err
	}
	taskRows := make([]hqTaskRow, 0)
	for rows.Next() {
		var item hqTaskRow
		if err = rows.Scan(&item.ID, &item.BotID, &item.SenderID, &item.Status, &item.Outcome, &item.Objective, &item.Summary, &item.CreatedAt); err != nil {
			rows.Close()
			return projection, err
		}
		taskRows = append(taskRows, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return projection, err
	}

	activeByBot := map[string]hqTaskRow{}
	recentIssueByBot := map[string]hqTaskRow{}
	for _, item := range taskRows {
		if item.Status == "running" || item.Status == "awaiting_approval" || item.Status == "queued" {
			if _, exists := activeByBot[item.BotID]; !exists {
				activeByBot[item.BotID] = item
			}
			continue
		}
		if hqAttentionKind(item.Status, item.Outcome) != "" {
			if _, exists := recentIssueByBot[item.BotID]; !exists {
				recentIssueByBot[item.BotID] = item
			}
		}
	}

	for _, bot := range bots {
		taskItem, hasActive := activeByBot[bot.ID]
		state := hqAgentState(bot.Status, "", "")
		agent := HQAgent{ID: bot.ID, Name: bot.Name, Nickname: bot.Nickname, State: state}
		if hasActive {
			agent.State = hqAgentState(bot.Status, taskItem.Status, taskItem.Outcome)
			agent.TaskID = taskItem.ID
			agent.TaskState = taskItem.Status
			agent.Objective = truncateUTF8Prefix(strings.TrimSpace(taskItem.Objective), 320)
			agent.SenderID = taskItem.SenderID
		} else if recent, ok := recentIssueByBot[bot.ID]; ok {
			agent.State = hqAgentState(bot.Status, recent.Status, recent.Outcome)
			agent.TaskID = recent.ID
			agent.TaskState = recent.Status
			agent.Objective = truncateUTF8Prefix(strings.TrimSpace(recent.Objective), 320)
			agent.SenderID = recent.SenderID
		}
		projection.Agents = append(projection.Agents, agent)
		switch agent.TaskState {
		case "running":
			projection.Summary.Working++
		case "queued":
			projection.Summary.Queued++
		case "awaiting_approval":
			projection.Summary.WaitingApproval++
		}
	}
	projection.Summary.Agents = len(projection.Agents)

	for _, approval := range approvals {
		if approval.Status != "pending" {
			continue
		}
		title := strings.TrimSpace(approval.Tool)
		if title == "" {
			title = strings.TrimSpace(approval.Action)
		}
		projection.Attention = append(projection.Attention, HQAttention{
			ID:        approval.ID,
			Kind:      "approval",
			BotID:     approval.BotID,
			TaskID:    approval.TaskID,
			Title:     title,
			Detail:    "Aguardando autorização para continuar.",
			CreatedAt: approval.CreatedAt,
		})
	}

	for _, item := range taskRows {
		kind := hqAttentionKind(item.Status, item.Outcome)
		if kind == "" {
			continue
		}
		title := truncateUTF8Prefix(strings.TrimSpace(item.Objective), 180)
		if title == "" {
			title = "Tarefa requer atenção"
		}
		detail := truncateUTF8Prefix(strings.TrimSpace(item.Summary), 320)
		projection.Attention = append(projection.Attention, HQAttention{
			ID:        item.ID,
			Kind:      kind,
			BotID:     item.BotID,
			TaskID:    item.ID,
			Title:     title,
			Detail:    detail,
			CreatedAt: item.CreatedAt,
		})
		if len(projection.Attention) >= 20 {
			break
		}
	}
	projection.Summary.Attention = len(projection.Attention)
	return projection, nil
}

func (a *application) hqHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	bots, err := a.bots(r.Context(), who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	approvals, err := a.approvals(r.Context(), who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	projection, err := a.hqProjection(r.Context(), who.workspace, bots, approvals)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, 200, projection)
}
