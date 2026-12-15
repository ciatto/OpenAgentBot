package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

type knowledgeRestoreInput struct {
	ExpectedRevision int `json:"expected_revision"`
	SourceRevision   int `json:"source_revision"`
}

func (a *application) restoreKnowledgeRevision(ctx context.Context, who actor, id string, req knowledgeRestoreInput) (int, error) {
	if who.role != "owner" || id == "" || req.SourceRevision <= 0 || req.ExpectedRevision <= req.SourceRevision {
		return 0, errInvalid
	}
	in := knowledgeVersionInput{ID: id, ExpectedRevision: req.ExpectedRevision}
	var tags json.RawMessage
	// Snapshots are immutable. The normal save path rechecks the current
	// revision and retention under the same workspace lock before writing.
	err := a.db.pool.QueryRow(ctx, `
 SELECT v.title,v.collection,v.content,v.tags,COALESCE(d.bot_id,'')
 FROM bot_knowledge_doc_versions v JOIN bot_knowledge_docs d ON d.workspace_id=v.workspace_id AND d.id=v.doc_id
 WHERE v.workspace_id=$1 AND v.doc_id=$2 AND v.revision=$3 AND d.revision=$4
 AND (v.retention_until IS NULL OR v.retention_until>now())
 AND (d.retention_until IS NULL OR d.retention_until>now())
 AND (v.retention_until IS NULL OR (d.retention_until IS NOT NULL AND d.retention_until<=v.retention_until))
 `, who.workspace, id, req.SourceRevision, req.ExpectedRevision).Scan(&in.Title, &in.Collection, &in.Content, &tags, &in.BotID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errKnowledgeRevisionConflict
	}
	if err != nil {
		return 0, err
	}
	if json.Unmarshal(tags, &in.Tags) != nil {
		return 0, errInvalid
	}
	_, rev, err := a.saveKnowledgeVersion(ctx, who, in)
	return rev, err
}
func (a *application) knowledgeRestoreHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in knowledgeRestoreInput
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	rev, err := a.restoreKnowledgeRevision(r.Context(), who, r.PathValue("id"), in)
	if err == errKnowledgeRevisionConflict || err == errKnowledgeRevisionLimit || err == errKnowledgeQuota {
		writeError(w, http.StatusConflict, err.Error(), "Versão indisponível, documento alterado ou limite atingido.")
		return
	}
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": r.PathValue("id"), "revision": rev})
}
