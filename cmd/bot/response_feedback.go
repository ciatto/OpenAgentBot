package main

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type responseFeedbackRecord struct {
	Rating    int       `json:"rating"`
	Reason    string    `json:"reason"`
	Note      string    `json:"note,omitempty"`
	MessageID string    `json:"message_id,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type responseFeedbackSummary struct {
	Positive int64                   `json:"positive"`
	Negative int64                   `json:"negative"`
	Current  *responseFeedbackRecord `json:"current,omitempty"`
}

type responseFeedbackInput struct {
	MessageID string `json:"message_id"`
	Rating    int    `json:"rating"`
	Reason    string `json:"reason"`
	Note      string `json:"note"`
}

func validResponseFeedbackReason(rating int, reason string) bool {
	reason = strings.TrimSpace(strings.ToLower(reason))
	if rating == 1 {
		return reason == "" || reason == "helpful"
	}
	if rating != -1 {
		return false
	}
	switch reason {
	case "incorrect", "shallow", "robotic", "irrelevant", "too_long", "too_short", "tool_problem", "other":
		return true
	default:
		return false
	}
}

func (a *application) responseFeedbackSummary(ctx context.Context, who actor, taskID string) (responseFeedbackSummary, error) {
	var out responseFeedbackSummary
	if err := a.db.pool.QueryRow(ctx, `
SELECT
 count(*) FILTER (WHERE rating=1),
 count(*) FILTER (WHERE rating=-1)
FROM bot_response_feedback
WHERE workspace_id=$1 AND task_id=$2
`, who.workspace, taskID).Scan(&out.Positive, &out.Negative); err != nil {
		return out, err
	}

	var current responseFeedbackRecord
	err := a.db.pool.QueryRow(ctx, `
SELECT rating,reason,note,message_id,updated_at
FROM bot_response_feedback
WHERE workspace_id=$1 AND task_id=$2 AND actor_id=$3
`, who.workspace, taskID, who.subject).
		Scan(&current.Rating, &current.Reason, &current.Note, &current.MessageID, &current.UpdatedAt)
	if err == nil {
		out.Current = &current
	} else if err != pgx.ErrNoRows {
		return out, err
	}
	return out, nil
}

func (a *application) responseFeedbackHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	taskID := strings.TrimSpace(r.PathValue("id"))
	if taskID == "" {
		apiError(w, errInvalid)
		return
	}

	var in responseFeedbackInput
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	in.MessageID = strings.TrimSpace(in.MessageID)
	in.Reason = strings.TrimSpace(strings.ToLower(in.Reason))
	in.Note = strings.TrimSpace(in.Note)

	if !validResponseFeedbackReason(in.Rating, in.Reason) ||
		len([]rune(in.Note)) > 500 ||
		len(in.MessageID) > 160 {
		apiError(w, errInvalid)
		return
	}
	if in.Rating == 1 && in.Reason == "" {
		in.Reason = "helpful"
	}

	ctx := r.Context()
	var exists bool
	if err := a.db.pool.QueryRow(ctx,
		"SELECT EXISTS(SELECT 1 FROM bot_tasks WHERE workspace_id=$1 AND id=$2)",
		who.workspace, taskID,
	).Scan(&exists); err != nil {
		apiError(w, err)
		return
	}
	if !exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}

	if in.MessageID != "" {
		var validMessage bool
		if err := a.db.pool.QueryRow(ctx, `
SELECT EXISTS(
 SELECT 1 FROM bot_messages
 WHERE workspace_id=$1 AND id=$2 AND task_id=$3 AND role='bot'
)
`, who.workspace, in.MessageID, taskID).Scan(&validMessage); err != nil {
			apiError(w, err)
			return
		}
		if !validMessage {
			apiError(w, errInvalid)
			return
		}
	}

	feedbackID := newID("feedback")
	_, err := a.db.pool.Exec(ctx, `
INSERT INTO bot_response_feedback(
 workspace_id,id,task_id,message_id,actor_id,rating,reason,note
)
VALUES($1,$2,$3,$4,$5,$6,$7,$8)
ON CONFLICT(workspace_id,task_id,actor_id)
DO UPDATE SET
 message_id=EXCLUDED.message_id,
 rating=EXCLUDED.rating,
 reason=EXCLUDED.reason,
 note=EXCLUDED.note,
 updated_at=now()
`,
		who.workspace, feedbackID, taskID, in.MessageID, who.subject,
		in.Rating, in.Reason, in.Note,
	)
	if err != nil {
		apiError(w, err)
		return
	}

	action := "response.feedback.positive"
	if in.Rating < 0 {
		action = "response.feedback.negative"
	}
	_, _ = a.db.pool.Exec(ctx,
		"INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,$3,$4)",
		who.workspace, who.subject, action, taskID,
	)
	log.Printf("ciatto-bot response-feedback task_id=%s rating=%d reason=%s", taskID, in.Rating, in.Reason)

	summary, err := a.responseFeedbackSummary(ctx, who, taskID)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}
