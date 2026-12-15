package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const knowledgeMaxBytes = 64 << 10
const knowledgeMaxRevisions = 20
const knowledgeMaxWorkspaceBytes = 8 << 20
const knowledgeMaxDocuments = 100

var knowledgeImportKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var errKnowledgeImportConflict = errors.New("KNOWLEDGE_IMPORT_KEY_CONFLICT")
var errKnowledgeQuota = errors.New("KNOWLEDGE_STORAGE_LIMIT")
var errKnowledgeLearningCapacity = errors.New("KNOWLEDGE_LEARNING_LIFETIME_LIMIT")

type knowledgeVersionInput struct {
	ID               string   `json:"id"`
	Collection       string   `json:"collection"`
	Title            string   `json:"title"`
	Content          string   `json:"content"`
	Tags             []string `json:"tags"`
	RetentionDays    int      `json:"retention_days"`
	BotID            string   `json:"bot_id,omitempty"`
	RequestKey       string   `json:"request_key,omitempty"`
	ExpectedRevision int      `json:"expected_revision"`
}

var errKnowledgeRevisionConflict = errors.New("KNOWLEDGE_REVISION_CONFLICT")
var errKnowledgeRevisionLimit = errors.New("KNOWLEDGE_REVISION_LIMIT")

// Map only the dedicated lifecycle guard SQLSTATEs. Existing imports retain
// their established errors and behavior.
func knowledgeLifecycleError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "CL001":
			return errKnowledgeImportConflict
		case "CL002":
			return errKnowledgeRevisionConflict
		case "CL003":
			return errKnowledgeLearningCapacity
		}
	}
	return err
}

func (a *application) saveKnowledgeVersion(ctx context.Context, who actor, in knowledgeVersionInput) (string, int, error) {
	if who.role != "owner" || who.workspace == "" || who.subject == "" {
		return "", 0, errInvalid
	}
	in.ID = strings.TrimSpace(in.ID)
	in.BotID = strings.TrimSpace(in.BotID)
	in.Title = strings.TrimSpace(in.Title)
	in.Content = strings.TrimSpace(in.Content)
	in.Collection = strings.TrimSpace(in.Collection)
	if in.Collection == "" {
		in.Collection = "general"
	}
	if len(in.BotID) > 128 || len(in.ID) > 128 || in.Title == "" || utf8.RuneCountInString(in.Title) > 160 || in.Content == "" || len(in.Content) > knowledgeMaxBytes || len(in.Collection) > 128 || len(in.Tags) > 32 || in.RetentionDays < 0 || in.RetentionDays > 3650 {
		return "", 0, errInvalid
	}
	for _, tag := range in.Tags {
		if len(tag) > 128 {
			return "", 0, errInvalid
		}
	}
	if in.Tags == nil {
		in.Tags = []string{}
	}
	tags, _ := json.Marshal(in.Tags)
	var retention *time.Time
	if in.RetentionDays > 0 {
		t := time.Now().UTC().Add(time.Duration(in.RetentionDays) * 24 * time.Hour)
		retention = &t
	}
	if in.RequestKey != "" && (!knowledgeImportKeyPattern.MatchString(in.RequestKey) || in.ID != "") {
		return "", 0, errInvalid
	}
	if in.ID == "" && in.ExpectedRevision != 0 {
		return "", 0, errInvalid
	}
	// All document saves take the same tenant lock before checking retained
	// bytes. Concurrent creates and revisions cannot race past the quota.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback(ctx)
	var status string
	if err = tx.QueryRow(ctx, "SELECT status FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if in.ID != "" {
				return "", 0, errKnowledgeRevisionConflict
			}
			return "", 0, errWorkspaceAccess
		}
		return "", 0, err
	}
	if status != "active" {
		return "", 0, errWorkspaceAccess
	}
	if in.BotID != "" {
		var active bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id=$2 AND status='active')", who.workspace, in.BotID).Scan(&active); err != nil {
			return "", 0, err
		}
		if !active {
			return "", 0, errInvalid
		}
	}
	var key, fingerprint string
	if in.ID == "" {
		canonical := in
		canonical.RequestKey = ""
		raw, err := json.Marshal(canonical)
		if err != nil {
			return "", 0, err
		}
		sum := sha256.Sum256(raw)
		fingerprint = hex.EncodeToString(sum[:])
		key = in.RequestKey
		// A content-derived default preserves older clients and makes identical
		// imports idempotent. Explicit keys permit intentionally distinct copies.
		if key == "" {
			key = "auto_" + fingerprint
		}
		var existingID, existingFingerprint string
		var existingRevision int
		var active bool
		err = tx.QueryRow(ctx, `
 SELECT id,import_fingerprint,revision,(retention_until IS NULL OR retention_until>now())
 FROM bot_knowledge_docs WHERE workspace_id=$1 AND import_key=$2
 `, who.workspace, key).Scan(&existingID, &existingFingerprint, &existingRevision, &active)
		if err == nil {
			if existingFingerprint != fingerprint || !active {
				return "", 0, errKnowledgeImportConflict
			}
			return existingID, existingRevision, tx.Commit(ctx)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", 0, err
		}
	}
	var count, storedBytes int64
	if err = tx.QueryRow(ctx, `
 SELECT (SELECT count(*) FROM bot_knowledge_docs WHERE workspace_id=$1),
 COALESCE((SELECT sum(octet_length(content)) FROM bot_knowledge_docs WHERE workspace_id=$1),0)
 +COALESCE((SELECT sum(octet_length(content)) FROM bot_knowledge_doc_versions WHERE workspace_id=$1),0)
 `, who.workspace).Scan(&count, &storedBytes); err != nil {
		return "", 0, err
	}
	if storedBytes+int64(len(in.Content)) > knowledgeMaxWorkspaceBytes || in.ID == "" && count >= knowledgeMaxDocuments {
		return "", 0, errKnowledgeQuota
	}
	if in.ID == "" {
		in.ID = newID("kdoc")
		_, err = tx.Exec(ctx, `
 INSERT INTO bot_knowledge_docs(workspace_id,id,collection,title,content,tags,retention_until,import_key,import_fingerprint,bot_id)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,NULLIF($10,''))`, who.workspace, in.ID, in.Collection, in.Title, in.Content, tags, retention, key, fingerprint, in.BotID)
		if err != nil {
			return "", 0, knowledgeLifecycleError(err)
		}
		return in.ID, 1, tx.Commit(ctx)
	}
	var revision int
	var oldRetention *time.Time
	var existingBotID string
	err = tx.QueryRow(ctx, `SELECT revision,retention_until,COALESCE(bot_id,'') FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2 FOR UPDATE`, who.workspace, in.ID).Scan(&revision, &oldRetention, &existingBotID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, errKnowledgeRevisionConflict
	}
	if err != nil {
		return "", 0, err
	}
	if in.ExpectedRevision != revision || existingBotID != in.BotID {
		return "", 0, errKnowledgeRevisionConflict
	}
	if revision >= knowledgeMaxRevisions {
		return "", 0, errKnowledgeRevisionLimit
	}
	// Updating content must not extend or remove the existing retention deadline
	// implicitly. This first increment retains the original expiry.
	if oldRetention != nil && (retention == nil || retention.After(*oldRetention)) {
		retention = oldRetention
	}
	if oldRetention != nil && !oldRetention.After(time.Now()) {
		return "", 0, errKnowledgeRevisionConflict
	}
	_, err = tx.Exec(ctx, `
 INSERT INTO bot_knowledge_doc_versions(workspace_id,doc_id,revision,collection,title,content,tags,retention_until,saved_at,replaced_by)
 SELECT workspace_id,id,revision,collection,title,content,tags,retention_until,updated_at,$3
 FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2`, who.workspace, in.ID, who.subject)
	if err != nil {
		return "", 0, err
	}
	_, err = tx.Exec(ctx, `
 UPDATE bot_knowledge_docs SET collection=$3,title=$4,content=$5,tags=$6,retention_until=$7,eval_score=0,revision=revision+1,updated_at=now()
 WHERE workspace_id=$1 AND id=$2`, who.workspace, in.ID, in.Collection, in.Title, in.Content, tags, retention)
	if err != nil {
		return "", 0, knowledgeLifecycleError(err)
	}
	if _, err = tx.Exec(ctx, "DELETE FROM bot_knowledge_chunks WHERE workspace_id=$1 AND doc_id=$2", who.workspace, in.ID); err != nil {
		return "", 0, err
	}
	return in.ID, revision + 1, tx.Commit(ctx)
}

type knowledgeHistoricalVersion struct {
	Revision   int       `json:"revision"`
	Title      string    `json:"title"`
	Collection string    `json:"collection"`
	Content    string    `json:"content"`
	SavedAt    time.Time `json:"saved_at"`
	ReplacedAt time.Time `json:"replaced_at"`
}

func (a *application) knowledgeVersionsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	if who.role != "owner" {
		writeError(w, http.StatusForbidden, "KNOWLEDGE_OWNER_REQUIRED", "Histórico disponível ao proprietário.")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	rows, err := a.db.pool.Query(r.Context(), `
 SELECT v.revision,v.title,v.collection,v.content,v.saved_at,v.replaced_at
 FROM bot_knowledge_doc_versions v JOIN bot_knowledge_docs d ON d.workspace_id=v.workspace_id AND d.id=v.doc_id
 WHERE v.workspace_id=$1 AND v.doc_id=$2
 AND (v.retention_until IS NULL OR v.retention_until>now())
 AND (d.retention_until IS NULL OR d.retention_until>now())
 ORDER BY v.revision DESC LIMIT 20`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	versions := []knowledgeHistoricalVersion{}
	for rows.Next() {
		var v knowledgeHistoricalVersion
		if err = rows.Scan(&v.Revision, &v.Title, &v.Collection, &v.Content, &v.SavedAt, &v.ReplacedAt); err != nil {
			apiError(w, err)
			return
		}
		versions = append(versions, v)
	}
	if err = rows.Err(); err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": versions})
}
