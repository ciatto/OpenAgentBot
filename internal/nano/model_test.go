package nano

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
)

// Synthetic weights span both signs, with no dependencies on shipped weights.
func fixture(format string, dim, vocab int) []byte {
	var specs []map[string]any
	var payload []byte
	for i, name := range []string{"embed.weight", "hidden.weight", "hidden.bias", "head.weight", "head.bias"} {
		shape := [][]int{{vocab, dim}, {dim, dim}, {dim}, {len(labels), dim}, {len(labels)}}[i]
		count := shape[0]
		dtype, scale := format, 0.0625
		start := len(payload)
		if len(shape) == 1 {
			dtype, scale = "fp32", 1
			for j := range count {
				payload = binary.LittleEndian.AppendUint32(payload, math.Float32bits(float32(j%3)/100))
			}
		} else {
			count *= shape[1]
			for j := range count {
				q := byte(int8((j*11+5)%16 - 8))
				if format == "int8" {
					payload = append(payload, q)
				} else if j%2 == 0 {
					payload = append(payload, q&15)
				} else {
					payload[len(payload)-1] |= q << 4
				}
			}
		}
		specs = append(specs, map[string]any{"name": name, "shape": shape, "dtype": dtype, "nbytes": len(payload) - start, "offset": start, "scale": scale})
	}
	header, _ := json.Marshal(map[string]any{"format": format, "config": map[string]any{"arch": "mlp", "dim": dim, "vocab": vocab, "max_tokens": 128, "ngrams": []int{3, 4}, "labels": labels}, "tensors": specs})
	data := binary.LittleEndian.AppendUint32([]byte("CIATTO1\n"), uint32(len(header)))
	return append(append(data, header...), payload...)
}

func sha(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func TestPackedParity(t *testing.T) {
	for _, d := range []int{1, 2, 3, 31, 32, 255, 256} {
		models := [2]*Model{}
		for k, f := range []string{"int4", "int8"} {
			b := fixture(f, d, 17)
			m, err := Load(b, sha(b))
			if err != nil || m.Format() != f {
				t.Fatal(f, d, err)
			}
			clear(b)
			models[k] = m
			for layer, w := range m.matrices {
				rows := []int{17, d, len(labels)}[layer]
				for row := range rows {
					x := make([]float64, d)
					w.addRow(x, row*d)
					sum := 1.0
					for j, v := range x {
						want := float64(((row*d+j)*11+5)%16-8) / 16
						if v != want {
							t.Fatalf("%s dim=%d layer=%d row=%d col=%d: %g != %g", f, d, layer, row, j, v, want)
						}
						sum += want * want
					}
					if w.dot(x, row*d, 1) != sum {
						t.Fatal("dot mismatch", f, d, layer, row)
					}
				}
			}
		}
		for _, text := range []string{"A", "Criar equipe ação Ç", "¿Cómo inicio?", "WORKFLOW 234", strings.Repeat("z", 4096)} {
			l, p := models[0].Predict(text)
			l8, p8 := models[1].Predict(text)
			if l != l8 || p != p8 || p <= 0 || p > 1 {
				t.Fatal(d, l, p, l8, p8)
			}
		}
	}
}

func TestInvalidModels(t *testing.T) {
	b := fixture("int4", 3, 17)
	if _, err := Load(b, ""); err == nil {
		t.Fatal("missing digest")
	}
	badBias := bytes.Clone(b)
	binary.LittleEndian.PutUint32(badBias[len(b)-4:], 0x7fc00000)
	for _, v := range [][]byte{b[:10], b[:len(b)-1], append(bytes.Clone(b), 0), badBias, bytes.Replace(b, []byte("mlp"), []byte("rnn"), 1), bytes.Replace(b, []byte("int4"), []byte("int8"), 1), bytes.Replace(b, []byte("CIATTO1"), []byte("CIATTO2"), 1)} {
		if _, err := Load(v, sha(v)); err == nil {
			t.Fatal("invalid model accepted")
		}
	}
}

func TestConcurrentPrediction(t *testing.T) {
	data := fixture("int4", 31, 17)
	m, err := Load(data, sha(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", "🌐---", strings.Repeat("a", 4097)} {
		if l, p := m.Predict(text); l != "unknown" || p != 0 {
			t.Fatal(l, p)
		}
	}
	label, p := m.Predict("Acao nino")
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				if l, q := m.Predict("AÇÃO, niño"); l != label || p != q {
					t.Error(l, q)
					return
				}
			}
		}()
	}
	wg.Wait()
}

// NANO_BENCH_MODEL optionally points to an offline CIATTO1 artifact.
// These benchmarks measure the inference kernel, not process or disk I/O.
func BenchmarkNano(b *testing.B) {
	for _, f := range []string{"int4", "int8", "artifact"} {
		data := fixture(f, 32, 3078)
		if f == "artifact" {
			path := os.Getenv("NANO_BENCH_MODEL")
			if path == "" {
				continue
			}
			var err error
			data, err = os.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
		}
		digest := sha(data)
		m, err := Load(data, digest)
		if err != nil {
			b.Fatal(err)
		}
		const query = "Preciso mesmo de uma chave de API?"
		b.Run(f+"/cold", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				fresh, err := Load(data, digest)
				if err != nil {
					b.Fatal(err)
				}
				fresh.Predict(query)
			}
		})
		b.Run(f+"/warm", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				m.Predict(query)
			}
		})
		b.Run(f+"/parallel", func(b *testing.B) {
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					m.Predict(query)
				}
			})
		})
	}
}

func TestBoundedCache(t *testing.T) {
	var c Cache
	a, b := fixture("int4", 3, 17), fixture("int8", 3, 17)
	digest := sha(a)
	first, err := c.Load(a, digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Load(b, digest); err == nil {
		t.Fatal("cache bypassed digest")
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if m, e := c.Load(a, digest); m != first || e != nil {
				t.Error("unexpected cache miss")
			}
		}()
	}
	wg.Wait()
	if _, err = c.Load(b, sha(b)); err != nil {
		t.Fatal(err)
	}
	again, err := c.Load(a, digest)
	if err != nil || again == first {
		t.Fatal("entry not evicted")
	}
	c.Reset()
	if m, e := c.Load(a, digest); m == again || e != nil {
		t.Fatal("reset failed")
	}
}

func BenchmarkCachedLoad(b *testing.B) {
	var c Cache
	data := fixture("int4", 32, 3078)
	digest := sha(data)
	if _, err := c.Load(data, digest); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.Load(data, digest); err != nil {
			b.Fatal(err)
		}
	}
}
