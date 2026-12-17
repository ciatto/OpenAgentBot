package runner

import (
	"encoding/json"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
)

// RunnerCapabilities describes the host machine and installed CLIs reported by ciatto-runner.
type RunnerCapabilities struct {
	OS                          string                        `json:"os"`
	Arch                        string                        `json:"arch"`
	Hostname                    string                        `json:"hostname"`
	Version                     string                        `json:"version"`
	BrowserAvailable            bool                          `json:"browser_available"`
	ComputerUseAvailable        bool                          `json:"computer_use_available"`
	TrainingEvaluationAvailable bool                          `json:"training_evaluation_available"`
	TrainingAvailable           bool                          `json:"training_available"`
	NanoAvailable               bool                          `json:"nano_available,omitempty"`
	NanoDatasetSHA256           string                        `json:"nano_dataset_sha256,omitempty"`
	Providers                   []providers.ProviderDetection `json:"providers"`
}

// HeartbeatRequest is sent periodically by ciatto-runner to the Ciatto Bot server.
type HeartbeatRequest struct {
	RunnerCapabilities
	SentAt time.Time `json:"sent_at"`
}

// JobAssignment is pushed over SSE from the Ciatto Bot server to a paired runner.
type TrainingAssignment struct {
	DatasetID     string `json:"dataset_id"`
	DatasetSHA256 string `json:"dataset_sha256"`
	DatasetJSONL  string `json:"dataset_jsonl"`
	Iterations    int    `json:"iterations"`
	Layers        int    `json:"layers"`
	MaxSeqLength  int    `json:"max_seq_length"`
	ReviewAck     string `json:"review_ack"`
}

type TrainingServeAssignment struct {
	TrainingJobID string `json:"training_job_id"`
	DatasetSHA256 string `json:"dataset_sha256"`
	AdapterSHA256 string `json:"adapter_sha256"`
	ModelRevision string `json:"model_revision"`
	Port          int    `json:"port"`
}

type JobAssignment struct {
	JobID         string                    `json:"job_id"`
	Kind          string                    `json:"kind"` // run_turn | steer | interrupt | compact | list_models | account_status | sign_in | list_files | read_file | git_diff | browser_action | computer_action | training_run | training_cancel | training_serve | training_unserve
	WorkspaceID   string                    `json:"workspace_id"`
	BotID         string                    `json:"bot_id,omitempty"`
	SessionKey    string                    `json:"session_key,omitempty"`
	Account       providers.AccountConfig   `json:"account,omitempty"`
	Primary       providers.ProviderTarget  `json:"primary,omitempty"`
	Accounts      []providers.AccountConfig `json:"accounts,omitempty"`
	Backups       []providers.BackupModel   `json:"backups,omitempty"`
	Request       providers.TurnRequest     `json:"request,omitempty"`
	Training      *TrainingAssignment       `json:"training,omitempty"`
	Nano          *NanoAssignment           `json:"nano,omitempty"`
	TrainingServe *TrainingServeAssignment  `json:"training_serve,omitempty"`
	Text          string                    `json:"text,omitempty"`
	Path          string                    `json:"path,omitempty"`
	Method        string                    `json:"method,omitempty"`
}

// JobEventBatch streams incremental provider events and final job results back to the server.
type JobEventBatch struct {
	JobID  string                         `json:"job_id"`
	Events []providers.StreamEvent        `json:"events,omitempty"`
	Result *providers.TurnExecutionOutput `json:"result,omitempty"`
	Data   json.RawMessage                `json:"data,omitempty"`
	Error  string                         `json:"error,omitempty"`
	Done   bool                           `json:"done,omitempty"`
}
