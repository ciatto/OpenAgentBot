package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Training datasets prepare explicit, reviewed examples for the existing
// Ciatto AI compiler. This API never reads conversations, trains a model,
// promotes an adapter, or sends examples to a provider.
const (
	trainingDatasetFormat      = "ciatto-ai-v1"
	maxTrainingExamples        = 256
	maxTrainingDatasetBytes    = 96 << 10
	maxTrainingDatasetVersions = 100
	trainingDatasetTimeout     = 10 * time.Second
)

var (
	trainingDatasetName   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,63}$`)
	errTrainingOwner      = errors.New("training dataset owner required")
	errTrainingNotFound   = errors.New("training dataset not found")
	errTrainingUnreviewed = errors.New("training dataset has unreviewed examples")
	errTrainingRevoked    = errors.New("training dataset revoked")
	errTrainingIntegrity  = errors.New("training dataset integrity mismatch")
	// Same best-effort credential checks as Ciatto AI's reviewed data compiler.
	// These checks do not replace the owner's privacy and rights review.
	trainingBlockedPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)-----BEGIN (?:RSA |EC |OPENSSH )?PRIVATE KEY-----`),
		regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`),
		regexp.MustCompile(`\b(?:sk_(?:live|test)_[A-Za-z0-9]{12,}|sk-[A-Za-z0-9_-]{20,})\b`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/-]{24,}`),
		regexp.MustCompile(`(?i)\b(?:password|api_key|private_key|secret_key|client_secret)\s*[=:]\s*['"]?[A-Za-z0-9/_+.-]{12,}`),
		regexp.MustCompile(`\b[A-Za-z0-9_-]{20,}\.[A-Za-z0-9_-]{20,}\.[A-Za-z0-9_-]{20,}\b`),
	}
)

// Field names are the input contract of scripts/local_inference_dataset.py
// in Ciatto AI, not a provider-specific or already-compiled training format.
type TrainingExample struct {
	ID          string `json:"id"`
	GroupID     string `json:"group_id"`
	ApprovalRef string `json:"approval_ref"`
	Kind        string `json:"kind"`
	Instruction string `json:"instruction"`
	Context     string `json:"context"`
	Completion  string `json:"completion"`
	Approved    bool   `json:"approved"`
	Verified    bool   `json:"verified"`
	Holdout     bool   `json:"holdout"`
}

type trainingDatasetInput struct {
	Name     string            `json:"name"`
	Version  int               `json:"version"`
	Examples []TrainingExample `json:"examples"`
}

type TrainingDataset struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Version        int        `json:"version"`
	Format         string     `json:"format"`
	SHA256         string     `json:"sha256"`
	ExampleCount   int        `json:"example_count"`
	ByteSize       int        `json:"byte_size"`
	ReviewComplete bool       `json:"review_complete"`
	CreatedBy      string     `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	RevokedAt      *time.Time `json:"revoked_at,omitempty"`
	RevokedBy      string     `json:"revoked_by,omitempty"`
}

type trainingDatasetDetail struct {
	Dataset  TrainingDataset   `json:"dataset"`
	Examples []TrainingExample `json:"examples"`
}

const trainingDatasetColumns = `id,name,version,format,sha256,example_count,byte_size,review_complete,created_by,created_at,revoked_at,revoked_by`

func scanTrainingDataset(row pgx.Row) (TrainingDataset, error) {
	var d TrainingDataset
	err := row.Scan(&d.ID, &d.Name, &d.Version, &d.Format, &d.SHA256, &d.ExampleCount, &d.ByteSize, &d.ReviewComplete, &d.CreatedBy, &d.CreatedAt, &d.RevokedAt, &d.RevokedBy)
	return d, err
}

func trainingText(value string, maximum int, required bool) (string, error) {
	value = strings.TrimSpace(value)
	if (required && value == "") || !utf8.ValidString(value) || strings.ContainsRune(value, 0) || utf8.RuneCountInString(value) > maximum {
		return "", errInvalid
	}
	for _, pattern := range trainingBlockedPatterns {
		if pattern.MatchString(value) {
			return "", errInvalid
		}
	}
	return value, nil
}

func trainingExampleLine(example TrainingExample) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(example); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Canonical order makes a retry with reordered examples idempotent. Splits
// remain the compiler's responsibility; group_id and holdout are preserved.
func canonicalTrainingExamples(input []TrainingExample) ([]TrainingExample, []byte, bool, error) {
	if len(input) == 0 || len(input) > maxTrainingExamples {
		return nil, nil, false, errInvalid
	}
	examples := append([]TrainingExample(nil), input...)
	seenIDs, seenInstructions := make(map[string]bool), make(map[string]bool)
	reviewComplete := true
	for i := range examples {
		e := &examples[i]
		if e.Kind != "code" && e.Kind != "operations" && e.Kind != "support" && e.Kind != "documentation" {
			return nil, nil, false, errInvalid
		}
		fields := []struct {
			value    *string
			maximum  int
			required bool
		}{
			{&e.ID, 120, true}, {&e.GroupID, 180, true},
			{&e.ApprovalRef, 256, e.Approved && e.Verified},
			{&e.Instruction, 10000, true}, {&e.Context, 10000, false},
			{&e.Completion, 30000, true},
		}
		for _, field := range fields {
			normalized, err := trainingText(*field.value, field.maximum, field.required)
			if err != nil {
				return nil, nil, false, err
			}
			*field.value = normalized
		}
		instructionHash := digest(e.Kind + "\n" + e.Instruction)
		if seenIDs[e.ID] || seenInstructions[instructionHash] {
			return nil, nil, false, errInvalid
		}
		seenIDs[e.ID], seenInstructions[instructionHash] = true, true
		reviewComplete = reviewComplete && e.Approved && e.Verified
	}
	sort.Slice(examples, func(i, j int) bool { return examples[i].ID < examples[j].ID })
	var payload bytes.Buffer
	for _, example := range examples {
		line, err := trainingExampleLine(example)
		if err != nil {
			return nil, nil, false, err
		}
		if payload.Len()+len(line) > maxTrainingDatasetBytes {
			return nil, nil, false, errInvalid
		}
		payload.Write(line)
	}
	return examples, payload.Bytes(), reviewComplete, nil
}

// The session actor supplies the workspace. Recheck current membership and
// suspension in the same transaction that reads/writes private training data.
func (a *application) beginTrainingDatasetTx(ctx context.Context, who actor) (pgx.Tx, error) {
	if who.role != "owner" || who.workspace == "" || who.subject == "" {
		return nil, errTrainingOwner
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	var workspace string
	err = tx.QueryRow(ctx, `SELECT w.id FROM bot_workspaces w
JOIN bot_workspace_members m ON m.workspace_id=w.id
WHERE w.id=$1 AND w.status='active' AND m.issuer=$2 AND m.subject=$3 AND m.role='owner' AND m.status='active'
FOR SHARE OF w,m`, who.workspace, strings.TrimRight(a.cfg.coreIssuer, "/"), who.subject).Scan(&workspace)
	if err != nil {
		_ = tx.Rollback(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errTrainingOwner
		}
		return nil, err
	}
	return tx, nil
}

func (a *application) createTrainingDataset(ctx context.Context, who actor, input trainingDatasetInput) (TrainingDataset, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, trainingDatasetTimeout)
	defer cancel()
	input.Name = strings.TrimSpace(input.Name)
	if !trainingDatasetName.MatchString(input.Name) || input.Version < 1 || input.Version > 1000000 {
		return TrainingDataset{}, false, errInvalid
	}
	examples, payload, reviewed, err := canonicalTrainingExamples(input.Examples)
	if err != nil {
		return TrainingDataset{}, false, err
	}
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		return TrainingDataset{}, false, err
	}
	defer tx.Rollback(ctx)
	// All versions in one workspace share the same admission lock. It bounds
	// storage under concurrent creates and serializes identical version keys.
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", who.workspace+":training-datasets"); err != nil {
		return TrainingDataset{}, false, err
	}
	existing, err := scanTrainingDataset(tx.QueryRow(ctx, "SELECT "+trainingDatasetColumns+" FROM bot_training_datasets WHERE workspace_id=$1 AND name=$2 AND version=$3", who.workspace, input.Name, input.Version))
	if err == nil {
		if existing.SHA256 != digest(string(payload)) {
			return TrainingDataset{}, false, errConflict
		}
		if existing.RevokedAt != nil {
			return TrainingDataset{}, false, errTrainingRevoked
		}
		return existing, false, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return TrainingDataset{}, false, err
	}
	var count int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM bot_training_datasets WHERE workspace_id=$1", who.workspace).Scan(&count); err != nil {
		return TrainingDataset{}, false, err
	}
	if count >= maxTrainingDatasetVersions {
		return TrainingDataset{}, false, errInvalid
	}
	id := newID("dataset")
	d, err := scanTrainingDataset(tx.QueryRow(ctx, `INSERT INTO bot_training_datasets
(workspace_id,id,name,version,format,sha256,example_count,byte_size,review_complete,created_by)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING `+trainingDatasetColumns,
		who.workspace, id, input.Name, input.Version, trainingDatasetFormat, digest(string(payload)), len(examples), len(payload), reviewed, who.subject))
	if err != nil {
		return TrainingDataset{}, false, err
	}
	for _, example := range examples {
		line, err := trainingExampleLine(example)
		if err != nil {
			return TrainingDataset{}, false, err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO bot_training_examples(workspace_id,dataset_id,id,payload,sha256)
VALUES($1,$2,$3,$4::jsonb,$5)`, who.workspace, id, example.ID, string(line), digest(string(line))); err != nil {
			return TrainingDataset{}, false, err
		}
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'training.dataset_created',$3)", who.workspace, who.subject, id); err != nil {
		return TrainingDataset{}, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return TrainingDataset{}, false, err
	}
	return d, true, nil
}

func trainingDatasetInTx(ctx context.Context, tx pgx.Tx, workspace, id string) (TrainingDataset, []TrainingExample, []byte, error) {
	d, err := scanTrainingDataset(tx.QueryRow(ctx, "SELECT "+trainingDatasetColumns+" FROM bot_training_datasets WHERE workspace_id=$1 AND id=$2 FOR SHARE", workspace, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return d, nil, nil, errTrainingNotFound
	}
	if err != nil {
		return d, nil, nil, err
	}
	rows, err := tx.Query(ctx, "SELECT id,payload,sha256 FROM bot_training_examples WHERE workspace_id=$1 AND dataset_id=$2 ORDER BY id LIMIT $3", workspace, id, maxTrainingExamples+1)
	if err != nil {
		return d, nil, nil, err
	}
	defer rows.Close()
	examples := make([]TrainingExample, 0, d.ExampleCount)
	for rows.Next() {
		var raw []byte
		var example TrainingExample
		var exampleID, hash string
		if err = rows.Scan(&exampleID, &raw, &hash); err != nil {
			return d, nil, nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&example); err != nil || example.ID != exampleID {
			return d, nil, nil, errTrainingIntegrity
		}
		line, err := trainingExampleLine(example)
		if err != nil || digest(string(line)) != hash {
			return d, nil, nil, errTrainingIntegrity
		}
		examples = append(examples, example)
	}
	if err = rows.Err(); err != nil {
		return d, nil, nil, err
	}
	canonical, payload, reviewed, err := canonicalTrainingExamples(examples)
	if err != nil || d.Format != trainingDatasetFormat || len(canonical) != d.ExampleCount || len(payload) != d.ByteSize || digest(string(payload)) != d.SHA256 || reviewed != d.ReviewComplete {
		return d, nil, nil, errTrainingIntegrity
	}
	return d, canonical, payload, nil
}

func privateTrainingResponse(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func writeTrainingDatasetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errTrainingOwner):
		writeError(w, http.StatusForbidden, "WORKSPACE_OWNER_REQUIRED", "Somente o dono ativo do workspace pode acessar conjuntos de treinamento.")
	case errors.Is(err, errTrainingNotFound):
		writeError(w, http.StatusNotFound, "TRAINING_DATASET_NOT_FOUND", "Conjunto de treinamento não encontrado.")
	case errors.Is(err, errTrainingUnreviewed):
		writeError(w, http.StatusConflict, "TRAINING_REVIEW_REQUIRED", "Todos os exemplos precisam de aprovação, verificação e referência de revisão antes da exportação.")
	case errors.Is(err, errTrainingRevoked):
		writeError(w, http.StatusConflict, "TRAINING_DATASET_REVOKED", "Esta versão foi revogada e não pode ser exportada ou reativada.")
	case errors.Is(err, errTrainingIntegrity):
		writeError(w, http.StatusConflict, "TRAINING_DATASET_INTEGRITY", "Não foi possível confirmar a integridade desta versão.")
	default:
		apiError(w, err)
	}
}

func (a *application) createTrainingDatasetHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	var input trainingDatasetInput
	if err := readBody(w, r, &input); err != nil {
		writeTrainingDatasetError(w, errInvalid)
		return
	}
	d, created, err := a.createTrainingDataset(r.Context(), who, input)
	if err != nil {
		writeTrainingDatasetError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, d)
}

func (a *application) trainingDatasetsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	ctx, cancel := context.WithTimeout(r.Context(), trainingDatasetTimeout)
	defer cancel()
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		writeTrainingDatasetError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, "SELECT "+trainingDatasetColumns+" FROM bot_training_datasets WHERE workspace_id=$1 ORDER BY created_at DESC,id LIMIT $2", who.workspace, maxTrainingDatasetVersions)
	if err != nil {
		writeTrainingDatasetError(w, err)
		return
	}
	datasets := make([]TrainingDataset, 0)
	for rows.Next() {
		d, scanErr := scanTrainingDataset(rows)
		if scanErr != nil {
			rows.Close()
			writeTrainingDatasetError(w, scanErr)
			return
		}
		datasets = append(datasets, d)
	}
	rows.Close()
	if err = rows.Err(); err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeTrainingDatasetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Datasets []TrainingDataset `json:"datasets"`
	}{datasets})
}

func (a *application) trainingDatasetHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	a.readTrainingDatasetHTTP(w, r, who, false)
}

func (a *application) exportTrainingDatasetHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	a.readTrainingDatasetHTTP(w, r, who, true)
}

func (a *application) readTrainingDatasetHTTP(w http.ResponseWriter, r *http.Request, who actor, export bool) {
	privateTrainingResponse(w)
	ctx, cancel := context.WithTimeout(r.Context(), trainingDatasetTimeout)
	defer cancel()
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		writeTrainingDatasetError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	d, examples, payload, err := trainingDatasetInTx(ctx, tx, who.workspace, r.PathValue("id"))
	if err == nil && export && d.RevokedAt != nil {
		err = errTrainingRevoked
	}
	if err == nil && export && !d.ReviewComplete {
		err = errTrainingUnreviewed
	}
	if err == nil && export {
		_, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'training.dataset_exported',$3)", who.workspace, who.subject, d.ID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeTrainingDatasetError(w, err)
		return
	}
	if export {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+d.ID+`.jsonl"`)
		w.Header().Set("X-Content-SHA256", d.SHA256)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
		return
	}
	writeJSON(w, http.StatusOK, trainingDatasetDetail{Dataset: d, Examples: examples})
}

func (a *application) revokeTrainingDatasetHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	ctx, cancel := context.WithTimeout(r.Context(), trainingDatasetTimeout)
	defer cancel()
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		writeTrainingDatasetError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	d, err := scanTrainingDataset(tx.QueryRow(ctx, "SELECT "+trainingDatasetColumns+" FROM bot_training_datasets WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, r.PathValue("id")))
	if errors.Is(err, pgx.ErrNoRows) {
		err = errTrainingNotFound
	}
	if err == nil && d.RevokedAt == nil {
		d, err = scanTrainingDataset(tx.QueryRow(ctx, `UPDATE bot_training_datasets SET revoked_at=now(),revoked_by=$3
WHERE workspace_id=$1 AND id=$2 RETURNING `+trainingDatasetColumns, who.workspace, d.ID, who.subject))
		if err == nil {
			_, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'training.dataset_revoked',$3)", who.workspace, who.subject, d.ID)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeTrainingDatasetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}
