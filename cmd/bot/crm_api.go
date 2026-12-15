package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/channels"
)

type crmContactView struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Email           string            `json:"email"`
	Phone           string            `json:"phone"`
	Company         string            `json:"company"`
	Stage           string            `json:"stage"`
	Tags            []string          `json:"tags"`
	ExternalHandles map[string]string `json:"external_handles"`
	Notes           string            `json:"notes"`
	OwnerBotID      string            `json:"owner_bot_id"`
	LastContactAt   *time.Time        `json:"last_contact_at,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

type crmInteractionView struct {
	ID        string    `json:"id"`
	ContactID string    `json:"contact_id"`
	Channel   string    `json:"channel"`
	Direction string    `json:"direction"`
	Summary   string    `json:"summary"`
	Sentiment string    `json:"sentiment"`
	CreatedAt time.Time `json:"created_at"`
}

func validCRMStage(s string) bool {
	switch s {
	case "lead", "qualified", "proposal", "customer", "archived":
		return true
	}
	return false
}

func (a *application) crmContactsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	stage := strings.TrimSpace(r.URL.Query().Get("stage"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,name,email,phone,company,stage,tags,external_handles,notes,owner_bot_id,last_contact_at,created_at,updated_at
FROM bot_crm_contacts
WHERE workspace_id=$1
  AND ($2='' OR stage=$2)
  AND ($3='' OR name ILIKE '%'||$3||'%' OR email ILIKE '%'||$3||'%' OR company ILIKE '%'||$3||'%' OR phone ILIKE '%'||$3||'%')
ORDER BY updated_at DESC LIMIT 200`, who.workspace, stage, q)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []crmContactView{}
	for rows.Next() {
		var c crmContactView
		var tagsRaw, handlesRaw []byte
		if rows.Scan(&c.ID, &c.Name, &c.Email, &c.Phone, &c.Company, &c.Stage, &tagsRaw, &handlesRaw, &c.Notes, &c.OwnerBotID, &c.LastContactAt, &c.CreatedAt, &c.UpdatedAt) == nil {
			_ = json.Unmarshal(tagsRaw, &c.Tags)
			_ = json.Unmarshal(handlesRaw, &c.ExternalHandles)
			if c.Tags == nil {
				c.Tags = []string{}
			}
			if c.ExternalHandles == nil {
				c.ExternalHandles = map[string]string{}
			}
			out = append(out, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"contacts": out})
}

func (a *application) crmContactSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID              string            `json:"id"`
		Name            string            `json:"name"`
		Email           string            `json:"email"`
		Phone           string            `json:"phone"`
		Company         string            `json:"company"`
		Stage           string            `json:"stage"`
		Tags            []string          `json:"tags"`
		ExternalHandles map[string]string `json:"external_handles"`
		Notes           string            `json:"notes"`
		OwnerBotID      string            `json:"owner_bot_id"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Name) == "" || len(in.Name) > 120 {
		apiError(w, errInvalid)
		return
	}
	if in.Stage == "" {
		in.Stage = "lead"
	}
	if !validCRMStage(in.Stage) {
		apiError(w, errInvalid)
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("crm")
	}
	if in.Tags == nil {
		in.Tags = []string{}
	}
	if in.ExternalHandles == nil {
		in.ExternalHandles = map[string]string{}
	}
	tagsJSON, _ := json.Marshal(in.Tags)
	handlesJSON, _ := json.Marshal(in.ExternalHandles)

	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_crm_contacts(workspace_id,id,name,email,phone,company,stage,tags,external_handles,notes,owner_bot_id)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
ON CONFLICT(workspace_id,id) DO UPDATE SET
 name=EXCLUDED.name,
 email=EXCLUDED.email,
 phone=EXCLUDED.phone,
 company=EXCLUDED.company,
 stage=EXCLUDED.stage,
 tags=EXCLUDED.tags,
 external_handles=EXCLUDED.external_handles,
 notes=EXCLUDED.notes,
 owner_bot_id=EXCLUDED.owner_bot_id,
 updated_at=now()`,
		who.workspace, id, strings.TrimSpace(in.Name), strings.TrimSpace(in.Email), strings.TrimSpace(in.Phone),
		strings.TrimSpace(in.Company), in.Stage, tagsJSON, handlesJSON, strings.TrimSpace(in.Notes), strings.TrimSpace(in.OwnerBotID))
	if err != nil {
		apiError(w, err)
		return
	}
	var out crmContactView
	var tRaw, hRaw []byte
	_ = a.db.pool.QueryRow(r.Context(), `
SELECT id,name,email,phone,company,stage,tags,external_handles,notes,owner_bot_id,last_contact_at,created_at,updated_at
FROM bot_crm_contacts WHERE workspace_id=$1 AND id=$2`, who.workspace, id).
		Scan(&out.ID, &out.Name, &out.Email, &out.Phone, &out.Company, &out.Stage, &tRaw, &hRaw, &out.Notes, &out.OwnerBotID, &out.LastContactAt, &out.CreatedAt, &out.UpdatedAt)
	_ = json.Unmarshal(tRaw, &out.Tags)
	_ = json.Unmarshal(hRaw, &out.ExternalHandles)
	writeJSON(w, http.StatusOK, out)
}

func (a *application) crmContactDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_crm_contacts WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) crmInteractionsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	contactID := strings.TrimSpace(r.PathValue("id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,contact_id,channel,direction,summary,sentiment,created_at
FROM bot_crm_interactions WHERE workspace_id=$1 AND contact_id=$2 ORDER BY created_at DESC LIMIT 100`, who.workspace, contactID)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []crmInteractionView{}
	for rows.Next() {
		var iv crmInteractionView
		if rows.Scan(&iv.ID, &iv.ContactID, &iv.Channel, &iv.Direction, &iv.Summary, &iv.Sentiment, &iv.CreatedAt) == nil {
			out = append(out, iv)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"interactions": out})
}

func (a *application) crmInteractionCreateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	contactID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Channel   string `json:"channel"`
		Direction string `json:"direction"`
		Summary   string `json:"summary"`
		Sentiment string `json:"sentiment"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Summary) == "" {
		apiError(w, errInvalid)
		return
	}
	if in.Channel == "" {
		in.Channel = "note"
	}
	if in.Direction == "" {
		in.Direction = "note"
	}
	if in.Direction != "inbound" && in.Direction != "outbound" && in.Direction != "note" {
		apiError(w, errInvalid)
		return
	}
	if in.Sentiment == "" {
		in.Sentiment = "neutral"
	}
	id := newID("crmi")
	now := time.Now().UTC()
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_crm_interactions(workspace_id,id,contact_id,channel,direction,summary,sentiment)
VALUES($1,$2,$3,$4,$5,$6,$7)`, who.workspace, id, contactID, in.Channel, in.Direction, strings.TrimSpace(in.Summary), in.Sentiment)
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_crm_contacts SET last_contact_at=$3,updated_at=now() WHERE workspace_id=$1 AND id=$2`, who.workspace, contactID, now)
	writeJSON(w, http.StatusOK, crmInteractionView{
		ID: id, ContactID: contactID, Channel: in.Channel, Direction: in.Direction, Summary: strings.TrimSpace(in.Summary), Sentiment: in.Sentiment, CreatedAt: now,
	})
}

func (a *application) recordExternalCRMInbound(ctx context.Context, ws, botID string, ev channels.InboundEvent) {
	var contactID string
	_ = a.db.pool.QueryRow(ctx, `
SELECT id FROM bot_crm_contacts
WHERE workspace_id=$1 AND (external_handles->>$2 = $3 OR ($4<>'' AND phone=$4)) LIMIT 1`,
		ws, ev.Platform, ev.ExternalSenderID, ev.ExternalSenderID).Scan(&contactID)
	now := time.Now().UTC()
	if contactID == "" {
		contactID = newID("crm")
		handles, _ := json.Marshal(map[string]string{ev.Platform: ev.ExternalSenderID})
		name := strings.TrimSpace(ev.SenderName)
		if name == "" {
			name = ev.ExternalSenderID
		}
		phone := ""
		if ev.Platform == channels.PlatformWhatsApp {
			phone = ev.ExternalSenderID
		}
		_, err := a.db.pool.Exec(ctx, `
INSERT INTO bot_crm_contacts(workspace_id,id,name,phone,stage,external_handles,owner_bot_id,last_contact_at)
VALUES($1,$2,$3,$4,'lead',$5,$6,$7)`, ws, contactID, name, phone, handles, botID, now)
		if err != nil {
			return
		}
	} else {
		_, _ = a.db.pool.Exec(ctx, `UPDATE bot_crm_contacts SET last_contact_at=$3,updated_at=now() WHERE workspace_id=$1 AND id=$2`, ws, contactID, now)
	}
	_, _ = a.db.pool.Exec(ctx, `
INSERT INTO bot_crm_interactions(workspace_id,id,contact_id,channel,direction,summary,sentiment)
VALUES($1,$2,$3,$4,'inbound',$5,'neutral')`, ws, newID("crmi"), contactID, ev.Platform, truncateUTF8Prefix(ev.Text, 500))
}
