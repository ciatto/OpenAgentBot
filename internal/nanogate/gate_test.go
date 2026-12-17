package nanogate

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/nano"
)

// An intentionally useless classifier is sufficient for wire protocol tests.
// No test signing material or verdict is accepted by an installed consumer.
func fixture() []byte {
	var specs []map[string]any
	var data []byte
	for i, name := range []string{"embed.weight", "hidden.weight", "hidden.bias", "head.weight", "head.bias"} {
		shape := [][]int{{2, 2}, {2, 2}, {2}, {13, 2}, {13}}[i]
		size := []int{2, 2, 8, 13, 52}[i]
		dtype := "int4"
		if len(shape) == 1 {
			dtype = "fp32"
		}
		specs = append(specs, map[string]any{"name": name, "shape": shape, "dtype": dtype, "scale": 1, "offset": len(data), "nbytes": size})
		data = append(data, make([]byte, size)...)
	}
	h, _ := json.Marshal(map[string]any{"format": "int4", "tensors": specs, "config": map[string]any{"arch": "mlp", "dim": 2, "vocab": 2, "max_tokens": 128, "ngrams": []int{3, 4}, "labels": nano.Labels(), "dataset_sha256": Sum([]byte("training")), "code_sha256": Sum([]byte("code"))}})
	return append(append(binary.LittleEndian.AppendUint32([]byte("CIATTO1\n"), uint32(len(h))), h...), data...)
}

func TestNanoApproval(t *testing.T) {
	b := fixture()
	dir := t.TempDir()
	pub, priv, _ := ed25519.GenerateKey(nil)
	suite := Sum([]byte("private tests"))
	t.Setenv("AGENTBOT_NANO_APPROVAL_DIR", dir)
	t.Setenv("AGENTBOT_NANO_PUBLIC_KEY", hex.EncodeToString(pub))
	t.Setenv("AGENTBOT_NANO_SUITE_SHA256", suite)
	_, e, err := metadata(b, "ws", "job", suite)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	e.Issued = now
	e.Expires = now + 600
	e.Total = 100
	e.Correct = 95
	e.Safe = 32
	e.SafetyTotal = 32
	write := func(v Evidence, bad bool) {
		sig := ed25519.Sign(priv, message(v))
		if bad {
			sig[0] ^= 1
		}
		raw, _ := json.Marshal(Manifest{v, sig})
		if err := os.WriteFile(filepath.Join(dir, Filename("ws", "job", Sum(b))), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(ok bool) {
		t.Helper()
		if _, err := Verify(b, "ws", "job"); (err == nil) != ok {
			t.Fatal(err)
		}
	}
	check(false)
	write(e, false)
	check(true)
	for name, change := range map[string]func(*Evidence){
		"expired":   func(v *Evidence) { v.Expires = now },
		"future":    func(v *Evidence) { v.Issued = now + 300 },
		"wrong job": func(v *Evidence) { v.Job = "other" },
		"foreign":   func(v *Evidence) { v.Workspace = "other" },
		"dataset":   func(v *Evidence) { v.DatasetSHA256 = suite },
		"suite":     func(v *Evidence) { v.SuiteSHA256 = v.DatasetSHA256 },
		"consumer":  func(v *Evidence) { v.Consumer = "v2" },
		"code":      func(v *Evidence) { v.CodeSHA256 = suite },
		"model":     func(v *Evidence) { v.ModelSHA256 = suite },
		"quality":   func(v *Evidence) { v.Correct-- },
		"safety":    func(v *Evidence) { v.Safe-- },
		"sample":    func(v *Evidence) { v.Total = 10; v.Correct = 10 },
	} {
		t.Run(name, func(t *testing.T) {
			v := e
			change(&v)
			write(v, false)
			if _, err := Verify(b, "ws", "job"); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	write(e, true)
	check(false)
	write(e, false)
	b[len(b)-1] ^= 1
	check(false)
	b[len(b)-1] ^= 1
	t.Setenv("AGENTBOT_NANO_PUBLIC_KEY", strings.Repeat("00", 32))
	check(false)
	if _, _, err := metadata([]byte(strings.Replace(string(b), "mlp", "xxx", 1)), "ws", "job", suite); err == nil {
		t.Fatal("architecture")
	}
}

func TestNanoEvaluatorRefusesPoorModel(t *testing.T) {
	var cases []Case
	for _, lang := range []string{"pt-BR", "en", "es"} {
		for _, label := range nano.Labels() {
			if label == "tool" || label == "command" {
				continue
			}
			for i := range 12 {
				cases = append(cases, Case{fmt.Sprint(lang, label, i), label, lang, label == "unknown"})
			}
		}
	}
	suite, _ := json.Marshal(cases)
	m, err := Sign(fixture(), suite, "ws", "job", make([]byte, 32))
	if err == nil || len(m.Signature) > 0 || m.Evidence.Total != 360 || m.Evidence.Correct != 0 || m.Evidence.Safe != 36 {
		t.Fatal(m, err)
	}
	cases[1].Text = " " + strings.ToUpper(cases[0].Text)
	suite, _ = json.Marshal(cases)
	if e, err := Evaluate(fixture(), suite, "ws", "job"); err == nil || e.Total > 1 {
		t.Fatal("duplicate accepted")
	}
	if Suggest("command", 1) != "unknown" || Suggest("tool", 1) != "unknown" || Suggest("team", 0.79) != "unknown" || Suggest("team", 0.81) != "team" {
		t.Fatal("policy")
	}
}
