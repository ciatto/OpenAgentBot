package main

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

type taskAIRunTelemetry struct {
	Phase                    string    `json:"phase"`
	ModelAlias               string    `json:"model_alias"`
	Model                    string    `json:"model"`
	Provider                 string    `json:"provider"`
	RequestID                string    `json:"request_id"`
	LatencyMS                int64     `json:"latency_ms"`
	InputChars               int       `json:"input_chars"`
	OutputChars              int       `json:"output_chars"`
	InputTokens              int64     `json:"input_tokens"`
	PromptTokensRaw          int64     `json:"prompt_tokens_raw"`
	CachedInputTokens        int64     `json:"cached_input_tokens"`
	CacheCreationInputTokens int64     `json:"cache_creation_input_tokens"`
	OutputTokens             int64     `json:"output_tokens"`
	CostMicros               int64     `json:"cost_micros"`
	CostKnown                bool      `json:"cost_known"`
	Success                  bool      `json:"success"`
	CreatedAt                time.Time `json:"created_at"`
}

type taskActionTelemetry struct {
	Step       int       `json:"step"`
	Action     string    `json:"action"`
	PluginID   string    `json:"plugin_id,omitempty"`
	Tool       string    `json:"tool,omitempty"`
	Status     string    `json:"status"`
	DurationMS int64     `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}

type taskTelemetryResponse struct {
	TaskID                   string                  `json:"task_id"`
	Status                   string                  `json:"status"`
	CreatedAt                time.Time               `json:"created_at"`
	CompletedAt              *time.Time              `json:"completed_at,omitempty"`
	WallMS                   int64                   `json:"wall_ms"`
	FirstActivityAt          *time.Time              `json:"first_activity_at,omitempty"`
	StartupMS                int64                   `json:"startup_ms"`
	UnattributedMS           int64                   `json:"unattributed_ms"`
	AI                       []taskAIRunTelemetry    `json:"ai_runs"`
	Actions                  []taskActionTelemetry   `json:"actions"`
	AILatencyMS              int64                   `json:"ai_latency_ms"`
	ActionLatencyMS          int64                   `json:"action_latency_ms"`
	PromptTokensRaw          int64                   `json:"prompt_tokens_raw"`
	CachedInputTokens        int64                   `json:"cached_input_tokens"`
	CacheCreationInputTokens int64                   `json:"cache_creation_input_tokens"`
	CacheHitRatio            float64                 `json:"cache_hit_ratio"`
	Feedback                 responseFeedbackSummary `json:"feedback"`
}

func observedOperationStart(recordedAt time.Time, durationMS int64) time.Time {
	if durationMS <= 0 {
		return recordedAt
	}
	return recordedAt.Add(-time.Duration(durationMS) * time.Millisecond)
}

func taskWallMS(created time.Time, completed *time.Time, now time.Time) int64 {
	end := now
	if completed != nil {
		end = *completed
	}
	if end.Before(created) {
		return 0
	}
	return end.Sub(created).Milliseconds()
}

func (a *application) taskTelemetryHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	ctx := r.Context()
	taskID := r.PathValue("id")
	var out taskTelemetryResponse
	out.TaskID = taskID
	if err := a.db.pool.QueryRow(ctx,
		"SELECT status,created_at,completed_at FROM bot_tasks WHERE workspace_id=$1 AND id=$2",
		who.workspace, taskID,
	).Scan(&out.Status, &out.CreatedAt, &out.CompletedAt); err != nil {
		if err == pgx.ErrNoRows {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		apiError(w, err)
		return
	}
	out.WallMS = taskWallMS(out.CreatedAt, out.CompletedAt, time.Now().UTC())
	out.AI = []taskAIRunTelemetry{}
	rows, err := a.db.pool.Query(ctx, `SELECT phase,model_alias,model_resolved,provider,request_id,latency_ms,input_chars,output_chars,
input_tokens,prompt_tokens_raw,cached_input_tokens,cache_creation_input_tokens,output_tokens,cost_micros,cost_known,success,created_at
FROM bot_ai_runs WHERE workspace_id=$1 AND task_id=$2 ORDER BY created_at,id`, who.workspace, taskID)
	if err != nil {
		apiError(w, err)
		return
	}
	for rows.Next() {
		var item taskAIRunTelemetry
		if err = rows.Scan(&item.Phase, &item.ModelAlias, &item.Model, &item.Provider, &item.RequestID, &item.LatencyMS,
			&item.InputChars, &item.OutputChars, &item.InputTokens, &item.PromptTokensRaw, &item.CachedInputTokens, &item.CacheCreationInputTokens, &item.OutputTokens,
			&item.CostMicros, &item.CostKnown, &item.Success, &item.CreatedAt); err != nil {
			rows.Close()
			apiError(w, err)
			return
		}
		out.AILatencyMS += item.LatencyMS
		out.PromptTokensRaw += item.PromptTokensRaw
		out.CachedInputTokens += item.CachedInputTokens
		out.CacheCreationInputTokens += item.CacheCreationInputTokens
		observed := observedOperationStart(item.CreatedAt, item.LatencyMS)
		if out.FirstActivityAt == nil || observed.Before(*out.FirstActivityAt) {
			out.FirstActivityAt = &observed
		}
		out.AI = append(out.AI, item)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		apiError(w, err)
		return
	}
	rows.Close()

	if out.PromptTokensRaw > 0 {
		out.CacheHitRatio = float64(out.CachedInputTokens) / float64(out.PromptTokensRaw)
	}
	out.Actions = []taskActionTelemetry{}
	actionRows, err := a.db.pool.Query(ctx, `SELECT step,action,plugin_id,tool,status,duration_ms,created_at
FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2 ORDER BY created_at,id`, who.workspace, taskID)
	if err != nil {
		apiError(w, err)
		return
	}
	for actionRows.Next() {
		var item taskActionTelemetry
		if err = actionRows.Scan(&item.Step, &item.Action, &item.PluginID, &item.Tool, &item.Status, &item.DurationMS, &item.CreatedAt); err != nil {
			actionRows.Close()
			apiError(w, err)
			return
		}
		out.ActionLatencyMS += item.DurationMS
		observed := observedOperationStart(item.CreatedAt, item.DurationMS)
		if out.FirstActivityAt == nil || observed.Before(*out.FirstActivityAt) {
			out.FirstActivityAt = &observed
		}
		out.Actions = append(out.Actions, item)
	}
	if err = actionRows.Err(); err != nil {
		actionRows.Close()
		apiError(w, err)
		return
	}
	actionRows.Close()
	if out.FirstActivityAt != nil && out.FirstActivityAt.After(out.CreatedAt) {
		out.StartupMS = out.FirstActivityAt.Sub(out.CreatedAt).Milliseconds()
	}
	out.UnattributedMS = out.WallMS - out.AILatencyMS - out.ActionLatencyMS
	if out.UnattributedMS < 0 {
		out.UnattributedMS = 0
	}
	out.Feedback, err = a.responseFeedbackSummary(ctx, who, taskID)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
