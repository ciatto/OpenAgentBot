package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Nano is an advisory classifier. It has no client, action or tool interface.
type nanoModel struct {
	dim, vocab, limit int
	labels            []string
	weights           [][]float64
}

var invalidModel = errors.New("invalid or unsupported Nano MLP INT4 model")
var labels = strings.Fields("agent command help limits onboarding provider segment skill team tool unknown workflow workspace")

func loadNano(b []byte, digest string) (*nanoModel, error) {
	if len(b) < 12 || len(b) > 1<<20 || string(b[:8]) != "CIATTO1\n" || fmt.Sprintf("%x", sha256.Sum256(b)) != digest {
		return nil, invalidModel
	}
	n := int(binary.LittleEndian.Uint32(b[8:12]))
	if n < 1 || n > len(b)-12 || n > 256<<10 {
		return nil, invalidModel
	}
	var h struct {
		Format string
		Config struct {
			Arch       string
			Dim, Vocab int
			Max        int `json:"max_tokens"`
			Ngrams     []int
			Labels     []string
		}
		Tensors []struct {
			Name, Dtype    string
			Offset, Nbytes int
			Shape          []int
			Scale          float64
		}
	}
	if json.Unmarshal(b[12:12+n], &h) != nil {
		return nil, invalidModel
	}
	c := h.Config
	d, v, k := c.Dim, c.Vocab, len(c.Labels)
	if h.Format != "int4" || c.Arch != "mlp" || !slices.Equal(c.Labels, labels) || !slices.Equal(c.Ngrams, []int{3, 4}) || c.Max < 1 || c.Max > 256 || d < 1 || d > 256 || v < 2 || v > 1<<20 || len(h.Tensors) != 5 {
		return nil, invalidModel
	}
	b = b[12+n:]
	m := &nanoModel{dim: d, vocab: v, limit: c.Max, labels: c.Labels}
	offset := 0
	for i, name := range []string{"embed.weight", "hidden.weight", "hidden.bias", "head.weight", "head.bias"} {
		t := h.Tensors[i]
		shape := [][]int{{v, d}, {d, d}, {d}, {k, d}, {k}}[i]
		count := shape[0]
		width, kind := count*4, "fp32"
		if len(shape) == 2 {
			count *= shape[1]
			width, kind = (count+1)/2, "int4"
		}
		if t.Name != name || t.Dtype != kind || t.Offset != offset || t.Nbytes != width || width > len(b) || !slices.Equal(shape, t.Shape) || t.Scale <= 0 || t.Scale > math.MaxFloat32 {
			return nil, invalidModel
		}
		w := make([]float64, count)
		for j := range w {
			if kind == "int4" {
				q := int8(b[j/2]>>(4*(j%2))<<4) >> 4
				w[j] = float64(q) * t.Scale
			} else {
				w[j] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[j*4:])))
				if math.IsNaN(w[j]) || math.IsInf(w[j], 0) {
					return nil, invalidModel
				}
			}
		}
		m.weights = append(m.weights, w)
		b = b[width:]
		offset += width
	}
	if len(b) > 0 {
		return nil, invalidModel
	}
	return m, nil
}

var tokenPattern = regexp.MustCompile("[a-z0-9]+")
var accents = []rune("áàâãäéèêëíìîïóòôõöúùûüçñ")

func fold(r rune) rune {
	if i := slices.Index(accents, r); i >= 0 {
		return rune("aaaaaeeeeiiiiooooouuuucn"[i])
	}
	return r
}
func (m *nanoModel) predict(text string) (string, float64) {
	x := make([]float64, m.dim)
	count := 0
	add := func(s string) {
		h := uint32(2166136261)
		for i := range len(s) {
			h = (h ^ uint32(s[i])) * 16777619
		}
		start := (1 + int(h%uint32(m.vocab-1))) * m.dim
		for i := range x {
			x[i] += m.weights[0][start+i]
		}
		count++
	}
	words := tokenPattern.FindAllString(strings.Map(fold, strings.ToLower(text)), -1)
outer:
	for _, word := range words {
		token := "^" + word + "$"
		add(token)
		if count == m.limit {
			break
		}
		for _, size := range []int{3, 4} {
			for i := 0; i+size <= len(token); i++ {
				add(token[i : i+size])
				if count == m.limit {
					break outer
				}
			}
		}
	}
	if count == 0 {
		return "unknown", 0
	}
	for i := range x {
		x[i] /= math.Sqrt(float64(count))
	}
	for _, layer := range []int{1, 3} {
		y := slices.Clone(m.weights[layer+1])
		for j := range y {
			for i, a := range x {
				y[j] += a * m.weights[layer][j*m.dim+i]
			}
			if layer == 1 {
				y[j] = max(0, y[j])
			}
		}
		x = y
	}
	peak := slices.Max(x)
	var sum float64
	for _, z := range x {
		sum += math.Exp(z - peak)
	}
	return m.labels[slices.Index(x, peak)], 1 / sum
}

func runNano(args []string) (output, int) {
	flags := flag.NewFlagSet("nano", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("model", "", "")
	digest := flags.String("sha256", "", "")
	text := flags.String("text", "", "")
	fail := func(msg string) (output, int) { return output{Command: "nano", Error: msg}, exitArgs }
	if flags.Parse(args) != nil || flags.NArg() != 0 || len(*digest) != 64 || len(*text) > 4096 || strings.TrimSpace(*text) == "" {
		return fail(usage())
	}
	f, err := os.Open(*path)
	if err != nil {
		return fail("model unavailable")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil {
		return fail("model unavailable")
	}
	m, err := loadNano(b, *digest)
	if err != nil {
		return fail(err.Error())
	}
	raw, p := m.predict(*text)
	intent := raw
	if p < 0.8 || raw == "command" || raw == "tool" {
		intent = "unknown"
	}
	result, _ := json.Marshal(map[string]any{"label": raw, "confidence": p, "suggestion": intent, "executed": false})
	return output{OK: true, Command: "nano", Status: "advisory", Result: result}, exitOK
}
