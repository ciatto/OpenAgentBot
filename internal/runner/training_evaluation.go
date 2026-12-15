package runner

import "regexp"

const TrainingEvaluationVersion = "mlx-holdout-loss-v1"

var trainingTestDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

// TrainingEvaluation contains no examples or generated text. Loss is in
// milli-nats, matching the precision reported by the installed MLX evaluator.
type TrainingEvaluation struct {
	Version       string `json:"version"`
	TestSHA256    string `json:"test_sha256"`
	Samples       int    `json:"samples"`
	BaselineMilli int64  `json:"baseline_milli"`
	AdapterMilli  int64  `json:"adapter_milli"`
}

func (e *TrainingEvaluation) Valid() bool {
	return e != nil && e.Version == TrainingEvaluationVersion && trainingTestDigest.MatchString(e.TestSHA256) &&
		e.Samples >= 10 && e.Samples <= 256 && e.BaselineMilli > 0 && e.BaselineMilli <= 1000000 &&
		e.AdapterMilli >= 0 && e.AdapterMilli <= 1000000
}

// Require a measurable reduction of at least 0.010 nats and 1% relative.
// This is a loss gate, not proof of task-level superiority.
func (e *TrainingEvaluation) Passed() bool {
	if !e.Valid() {
		return false
	}
	improvement := e.BaselineMilli - e.AdapterMilli
	return improvement >= 10 && improvement*100 >= e.BaselineMilli
}
