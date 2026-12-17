package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestNanoLocalOnly(t *testing.T) {
	t.Setenv("CIATTO_BOT_API_TOKEN_FILE", "missing")
	t.Setenv("CIATTO_BOT_API_TOKEN", "unused")
	specs := []map[string]any{}
	var payload []byte
	for i, name := range []string{"embed.weight", "hidden.weight", "hidden.bias", "head.weight", "head.bias"} {
		shape := [][]int{{2, 2}, {2, 2}, {2}, {13, 2}, {13}}[i]
		size := []int{2, 2, 8, 13, 52}[i]
		dtype := "int4"
		if len(shape) == 1 {
			dtype = "fp32"
		}
		specs = append(specs, map[string]any{"name": name, "shape": shape, "dtype": dtype, "nbytes": size, "scale": 1, "offset": len(payload)})
		payload = append(payload, make([]byte, size)...)
	}
	binary.LittleEndian.PutUint32(payload[len(payload)-48:], 0x41200000) // high-confidence command
	h, _ := json.Marshal(map[string]any{"config": map[string]any{"labels": labels, "dim": 2, "vocab": 2, "arch": "mlp", "max_tokens": 128, "ngrams": []int{3, 4}}, "format": "int4", "tensors": specs})
	b := binary.LittleEndian.AppendUint32([]byte("CIATTO1\n"), uint32(len(h)))
	b = append(append(b, h...), payload...)
	path := filepath.Join(t.TempDir(), "model")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(b))
	if _, code := run(context.Background(), []string{"nano", "--model", path, "--sha256", digest, "--text", "test"}); code == 0 {
		t.Fatal("unsigned model accepted")
	}
	out, code := run(context.Background(), []string{"nano", "--experimental", "--model", path, "--sha256", digest, "--text", "executar comando"})
	var got struct {
		Label, Suggestion string
		Executed          bool
	}
	if code != 0 || json.Unmarshal(out.Result, &got) != nil || got.Label != "command" || got.Suggestion != "unknown" || got.Executed || out.Status != "advisory" {
		t.Fatal(out)
	}
	if _, err := loadNano(b, ""); err == nil {
		t.Fatal("no digest")
	}
	for _, bad := range [][]byte{b[:11], b[:len(b)-1], append(b, 0)} {
		if _, err := loadNano(bad, fmt.Sprintf("%x", sha256.Sum256(bad))); err == nil {
			t.Fatal("bad model accepted")
		}
	}
}
