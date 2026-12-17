package runner

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"github.com/ciatto/OpenAgentBot/internal/nano"
	"regexp"
)

type NanoAssignment struct {
	JobID         string `json:"job_id"`
	WorkspaceID   string `json:"workspace_id"`
	DatasetSHA256 string `json:"dataset_sha256"`
	Arch          string `json:"arch"`
	Params        int    `json:"params"`
	Epochs        int    `json:"epochs"`
	Seed          int    `json:"seed"`
}

var nanoID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var nanoDigest = regexp.MustCompile("^[0-9a-f]{64}$")

func (a NanoAssignment) Valid() bool {
	return nanoID.MatchString(a.JobID) && nanoID.MatchString(a.WorkspaceID) && nanoDigest.MatchString(a.DatasetSHA256) && (a.Arch == "mlp" || a.Arch == "fasttext" || a.Arch == "hybrid") && (a.Params == 100000 || a.Params == 500000) && a.Epochs >= 1 && a.Epochs <= 5 && a.Seed >= 0 && a.Seed <= 2147483647
}

type NanoResult struct {
	JobID             string  `json:"job_id"`
	WorkspaceID       string  `json:"workspace_id"`
	DatasetSHA256     string  `json:"dataset_sha256"`
	ModelSHA256       string  `json:"model_sha256"`
	Bytes             int     `json:"bytes"`
	Accuracy          float64 `json:"accuracy"`
	F1                float64 `json:"f1"`
	ChallengeAccuracy float64 `json:"challenge_accuracy"`
	ModelBase64       string  `json:"model_base64,omitempty"`
}

func (r NanoResult) Valid(a NanoAssignment) bool {
	if !a.Valid() || r.JobID != a.JobID || r.WorkspaceID != a.WorkspaceID || r.DatasetSHA256 != a.DatasetSHA256 || r.Bytes < 13 || r.Bytes > 350000 || len(r.ModelBase64) != base64.StdEncoding.EncodedLen(r.Bytes) {
		return false
	}
	for _, v := range []float64{r.Accuracy, r.F1, r.ChallengeAccuracy} {
		if !(v >= 0 && v <= 1) {
			return false
		}
	}
	b, err := base64.StdEncoding.Strict().DecodeString(r.ModelBase64)
	if err != nil || len(b) != r.Bytes || string(b[:8]) != "CIATTO1\n" {
		return false
	}
	sum := sha256.Sum256(b)
	n := binary.LittleEndian.Uint32(b[8:12])
	if hex.EncodeToString(sum[:]) != r.ModelSHA256 || n > 65536 || int(n)+12 >= len(b) {
		return false
	}
	var h struct {
		Format string
		Config struct {
			Arch    string
			Dataset string `json:"dataset_sha256"`
			Params  int    `json:"target_params"`
			Epochs  int
			Seed    int
			Code    string `json:"code_sha256"`
		}
	}
	if json.Unmarshal(b[12:12+n], &h) != nil {
		return false
	}
	// Experimental non-MLP jobs may be registered but are never CLI-compatible.
	if a.Arch == "mlp" {
		if _, err := nano.Load(b, r.ModelSHA256); err != nil {
			return false
		}
	}
	c := h.Config
	return h.Format == "int4" && c.Arch == a.Arch && c.Dataset == a.DatasetSHA256 && c.Params == a.Params && c.Epochs == a.Epochs && c.Seed == a.Seed && nanoDigest.MatchString(c.Code)
}
