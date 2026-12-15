package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func reviewedTrainingExample(id string) TrainingExample {
	return TrainingExample{
		ID: id, GroupID: "synthetic-case-" + id, ApprovalRef: "test:independent-review-" + id,
		Kind: "documentation", Instruction: "Document the synthetic function " + id,
		Context:    "Synthetic unit-test fixture; no customer data.",
		Completion: "This function returns an explicitly supplied synthetic value.",
		Approved:   true, Verified: true,
	}
}

func TestTrainingExamplesCanonicalCompilerContract(t *testing.T) {
	a, b := reviewedTrainingExample("alpha"), reviewedTrainingExample("beta")
	a.Instruction = "  Explique ação <&> em português.  "
	a.Holdout = true
	canonical, payload, reviewed, err := canonicalTrainingExamples([]TrainingExample{b, a})
	if err != nil || !reviewed || len(canonical) != 2 || canonical[0].ID != "alpha" {
		t.Fatalf("canonical result count=%d reviewed=%v err=%v", len(canonical), reviewed, err)
	}
	_, replay, _, err := canonicalTrainingExamples([]TrainingExample{a, b})
	if err != nil || !bytes.Equal(payload, replay) {
		t.Fatal("example ordering changed the immutable version hash")
	}
	if a.Instruction != "  Explique ação <&> em português.  " {
		t.Fatal("normalization mutated caller data")
	}
	lines := bytes.Split(bytes.TrimSuffix(payload, []byte("\n")), []byte("\n"))
	if len(lines) != 2 || !bytes.HasSuffix(payload, []byte("\n")) {
		t.Fatal("export is not newline-delimited JSON")
	}
	var first TrainingExample
	decoder := json.NewDecoder(bytes.NewReader(lines[0]))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&first); err != nil || !first.Holdout || !first.Approved || !first.Verified || first.GroupID != a.GroupID || first.ApprovalRef != a.ApprovalRef || first.Instruction != strings.TrimSpace(a.Instruction) {
		t.Fatalf("compiler provenance/review contract lost: %v", err)
	}
	if !bytes.Contains(payload, []byte("ação <&>")) {
		t.Fatal("UTF-8 or harmless code characters were altered")
	}
}

func TestTrainingExamplesRejectInvalidOrSensitiveInput(t *testing.T) {
	base := reviewedTrainingExample("sample")
	cases := []struct {
		name   string
		change func(*TrainingExample)
	}{
		{"missing ID", func(e *TrainingExample) { e.ID = "" }},
		{"missing group", func(e *TrainingExample) { e.GroupID = " " }},
		{"missing approval", func(e *TrainingExample) { e.ApprovalRef = "" }},
		{"unsupported kind", func(e *TrainingExample) { e.Kind = "conversation" }},
		{"empty instruction", func(e *TrainingExample) { e.Instruction = " " }},
		{"long instruction", func(e *TrainingExample) { e.Instruction = strings.Repeat("é", 10001) }},
		{"long completion", func(e *TrainingExample) { e.Completion = strings.Repeat("x", 30001) }},
		{"null byte", func(e *TrainingExample) { e.Context = "x\x00y" }},
		{"bad UTF-8", func(e *TrainingExample) { e.Context = string([]byte{255}) }},
		{"bearer", func(e *TrainingExample) { e.Context = "Bearer " + strings.Repeat("a", 30) }},
		{"private key", func(e *TrainingExample) { e.Completion = "-----BEGIN OPENSSH PRIVATE KEY-----" }},
		{"provider credential", func(e *TrainingExample) { e.Instruction = "sk-" + strings.Repeat("a", 28) }},
		{"credential in provenance", func(e *TrainingExample) { e.ApprovalRef = "client_secret=" + strings.Repeat("a", 20) }},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			example := base
			tt.change(&example)
			if _, _, _, err := canonicalTrainingExamples([]TrainingExample{example}); err == nil {
				t.Fatal("invalid example accepted")
			}
		})
	}
	if _, _, _, err := canonicalTrainingExamples(nil); err == nil {
		t.Fatal("empty dataset accepted")
	}
	if _, _, _, err := canonicalTrainingExamples(make([]TrainingExample, maxTrainingExamples+1)); err == nil {
		t.Fatal("example count limit bypassed")
	}
	duplicate := base
	duplicate.ID = "different-id"
	duplicate.GroupID = "different-source"
	if _, _, _, err := canonicalTrainingExamples([]TrainingExample{base, duplicate}); err == nil {
		t.Fatal("identical instructions could leak between compiler splits")
	}
	duplicate = reviewedTrainingExample("sample")
	duplicate.Instruction = "A different instruction with a reused row id"
	if _, _, _, err := canonicalTrainingExamples([]TrainingExample{base, duplicate}); err == nil {
		t.Fatal("duplicate example id accepted")
	}
	// Individual Unicode character counts fit the compiler, but serialized
	// bytes must still obey the independently bounded API/storage budget.
	large := base
	large.Completion = strings.Repeat("界", 30000)
	large.Context = strings.Repeat("界", 3000)
	if _, _, _, err := canonicalTrainingExamples([]TrainingExample{large}); err == nil {
		t.Fatal("dataset byte limit bypassed")
	}
}

func TestTrainingExamplesDoNotInferReview(t *testing.T) {
	for _, approved := range []bool{false, true} {
		for _, verified := range []bool{false, true} {
			e := reviewedTrainingExample("review")
			e.Approved, e.Verified = approved, verified
			if !approved || !verified {
				e.ApprovalRef = ""
			}
			rows, _, complete, err := canonicalTrainingExamples([]TrainingExample{e})
			if err != nil || complete != (approved && verified) || rows[0].Approved != approved || rows[0].Verified != verified {
				t.Fatalf("review assertions changed approved=%v verified=%v complete=%v err=%v", approved, verified, complete, err)
			}
		}
	}
}
