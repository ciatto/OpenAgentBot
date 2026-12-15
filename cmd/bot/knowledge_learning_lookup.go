package main

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"time"
)

var protectedLearningKeyPattern = regexp.MustCompile(`^ciatto_learning_v1_[a-f0-9]{64}$`)
var protectedDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type knowledgeLearningLookup struct {
	Key               string     `json:"key"`
	Status            string     `json:"status"`
	DocumentID        string     `json:"document_id,omitempty"`
	BotID             string     `json:"bot_id,omitempty"`
	Revision          int        `json:"revision,omitempty"`
	Collection        string     `json:"collection,omitempty"`
	ImportFingerprint string     `json:"import_fingerprint,omitempty"`
	TitleSHA256       string     `json:"title_sha256,omitempty"`
	ContentSHA256     string     `json:"content_sha256,omitempty"`
	RetentionUntil    *time.Time `json:"retention_until,omitempty"`
}

func (a *application) lookupLearningVersion(ctx context.Context, who actor, key string) (knowledgeLearningLookup, error) {
	var zero knowledgeLearningLookup
	if who.role != "owner" || who.workspace == "" || who.subject == "" || !protectedLearningKeyPattern.MatchString(key) {
		return zero, errInvalid
	}
	var raw []byte
	if err := a.db.pool.QueryRow(ctx, "SELECT public.bot_knowledge_learning_lookup($1,$2)", who.workspace, key).Scan(&raw); err != nil {
		return zero, err
	}
	var v knowledgeLearningLookup
	if len(raw) > 4096 || json.Unmarshal(raw, &v) != nil || v.Key != key {
		return zero, errInvalid
	}
	switch v.Status {
	case "absent", "revoked", "expired":
		if v.DocumentID != "" || v.BotID != "" || v.Revision != 0 || v.Collection != "" || v.ImportFingerprint != "" || v.TitleSHA256 != "" || v.ContentSHA256 != "" || v.RetentionUntil != nil {
			return zero, errInvalid
		}
	case "active":
		if v.DocumentID == "" || len(v.DocumentID) > 128 || len(v.BotID) > 128 || v.Revision != 1 || len(v.Collection) > 128 || !protectedDigestPattern.MatchString(v.ImportFingerprint) || !protectedDigestPattern.MatchString(v.TitleSHA256) || !protectedDigestPattern.MatchString(v.ContentSHA256) {
			return zero, errInvalid
		}
	default:
		return zero, errInvalid
	}
	return v, nil
}

func (a *application) knowledgeLearningLookupHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	// Existing owner/session middleware establishes workspace. Do not accept
	// any workspace override or return raw knowledge/approval material.
	if len(r.URL.Query()) != 0 {
		apiError(w, errInvalid)
		return
	}
	v, err := a.lookupLearningVersion(r.Context(), who, r.PathValue("key"))
	if err != nil {
		apiError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, v)
}
