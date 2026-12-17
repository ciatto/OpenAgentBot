// Package nano provides the portable, offline CIATTO1 advisory classifier.
// It has no tool, network, credential or action interface.
package nano

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// Model is immutable. Callers can retain one validated instance per active
// digest and share it across goroutines without sharing scratch space.
type Model struct {
	dim, vocab, limit int
	format            string
	matrices          [3]matrix
	biases            [2][]float64
}

// Keep the quantized payload and decode via a small exact lookup table.
// This retains the original order and precision of floating-point sums.
type matrix struct {
	codes []byte
	table []float64
}

func (m *Model) Format() string { return m.format }
func Labels() []string          { return slices.Clone(labels) }

var invalidModel = errors.New("invalid or unsupported Nano MLP INT4/INT8 model")
var labels = strings.Fields("agent command help limits onboarding provider segment skill team tool unknown workflow workspace")

// Cache retains at most one immutable model. Scope each Cache to one
// workspace and authenticated consumer. Do not copy a Cache after first use.
// A cache hit still verifies the input bytes. This does not confer trust.
type Cache struct {
	mu     sync.Mutex
	digest string
	model  *Model
}

// Reset drops the cached reference without interrupting in-flight predictions.
func (c *Cache) Reset() {
	c.mu.Lock()
	c.digest, c.model = "", nil
	c.mu.Unlock()
}

func (c *Cache) Load(b []byte, digest string) (*Model, error) {
	if !validDigest(b, digest) {
		return nil, invalidModel
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.digest == digest {
		return c.model, nil
	}
	m, err := decode(b)
	if err == nil {
		c.digest, c.model = digest, m
	}
	return m, err
}

func validDigest(b []byte, digest string) bool {
	return len(b) >= 12 && len(b) <= 1<<20 && string(b[:8]) == "CIATTO1\n" && fmt.Sprintf("%x", sha256.Sum256(b)) == digest
}

// Load checks the wire format and digest. Callers must authenticate the
// expected digest separately before using a model in a trusted workflow.
func Load(b []byte, digest string) (*Model, error) {
	if !validDigest(b, digest) {
		return nil, invalidModel
	}
	return decode(b)
}

func decode(b []byte) (*Model, error) {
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
	if (h.Format != "int4" && h.Format != "int8") || c.Arch != "mlp" || !slices.Equal(c.Labels, labels) || !slices.Equal(c.Ngrams, []int{3, 4}) || c.Max < 1 || c.Max > 256 || d < 1 || d > 256 || v < 2 || v > 1<<20 || len(h.Tensors) != 5 {
		return nil, invalidModel
	}
	b = slices.Clone(b[12+n:])
	m := &Model{dim: d, vocab: v, limit: c.Max, format: h.Format}
	offset := 0
	for i, name := range []string{"embed.weight", "hidden.weight", "hidden.bias", "head.weight", "head.bias"} {
		t := h.Tensors[i]
		shape := [][]int{{v, d}, {d, d}, {d}, {k, d}, {k}}[i]
		count := shape[0]
		width, kind := count*4, "fp32"
		if len(shape) == 2 {
			count *= shape[1]
			width, kind = count, h.Format
			if kind == "int4" {
				width = (count + 1) / 2
			}
		}
		if t.Name != name || t.Dtype != kind || t.Offset != offset || t.Nbytes != width || width > len(b) || !slices.Equal(shape, t.Shape) || t.Scale <= 0 || t.Scale > math.MaxFloat32 {
			return nil, invalidModel
		}

		if kind == "fp32" {
			w := make([]float64, count)
			for j := range w {
				w[j] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[j*4:])))
				if math.IsNaN(w[j]) || math.IsInf(w[j], 0) {
					return nil, invalidModel
				}
			}
			m.biases[i/2-1] = w
		} else {
			size := 16
			if kind == "int8" {
				size = 256
			}
			table := make([]float64, size)
			for code := range table {
				q := code
				if q >= size/2 {
					q -= size
				}
				table[code] = float64(q) * t.Scale
			}
			m.matrices[(i+1)/2] = matrix{b[:width:width], table}
		}
		b = b[width:]
		offset += width
	}
	if len(b) != 0 {
		return nil, invalidModel
	}
	return m, nil
}

// Both addRow and dot handle odd dimensions, including rows whose first
// element occupies the high nibble of the previous row's last byte.
func (m *matrix) addRow(x []float64, start int) {
	if len(m.table) == 256 {
		for i, code := range m.codes[start : start+len(x)] {
			x[i] += m.table[code]
		}
		return
	}
	if start&1 != 0 {
		x[0] += m.table[m.codes[start/2]>>4]
		x = x[1:]
		start++
	}
	raw := m.codes[start/2:]
	for i, b := range raw[:len(x)/2] {
		x[2*i] += m.table[b&15]
		x[2*i+1] += m.table[b>>4]
	}
	if len(x)&1 != 0 {
		x[len(x)-1] += m.table[raw[len(x)/2]&15]
	}
}

func (m *matrix) dot(x []float64, start int, sum float64) float64 {
	if len(m.table) == 256 {
		for i, code := range m.codes[start : start+len(x)] {
			sum += x[i] * m.table[code]
		}
		return sum
	}
	if start&1 != 0 {
		sum += x[0] * m.table[m.codes[start/2]>>4]
		x = x[1:]
		start++
	}
	raw := m.codes[start/2:]
	for i, b := range raw[:len(x)/2] {
		sum += x[2*i] * m.table[b&15]
		sum += x[2*i+1] * m.table[b>>4]
	}
	if len(x)&1 != 0 {
		sum += x[len(x)-1] * m.table[raw[len(x)/2]&15]
	}
	return sum
}

var accents = []rune("áàâãäéèêëíìîïóòôõöúùûüçñ")

func fold(r rune) rune {
	if i := slices.Index(accents, r); i >= 0 {
		return rune("aaaaaeeeeiiiiooooouuuucn"[i])
	}
	return r
}

// Predict returns the raw top label and confidence. Policy and authorization
// are outside the model. Empty or oversized inputs always abstain.
func (m *Model) Predict(text string) (string, float64) {
	if len(text) > 4096 {
		return "unknown", 0
	}
	var input, hidden [256]float64
	x := input[:m.dim]
	count := 0
	add := func(token []byte) {
		h := uint32(2166136261)
		for _, b := range token {
			h = (h ^ uint32(b)) * 16777619
		}
		m.matrices[0].addRow(x, (1+int(h%uint32(m.vocab-1)))*m.dim)
		count++
	}
	// Match [a-z0-9]+ after lowercasing and accent folding. Process each
	// word in place and stop as soon as the token budget is exhausted.
	var token [4098]byte
	token[0] = '^'
	n := 1
	flush := func() {
		if n == 1 {
			return
		}
		token[n] = '$'
		word := token[:n+1]
		n = 1
		add(word)
		for size := 3; size <= 4; size++ {
			for i := 0; i+size <= len(word) && count < m.limit; i++ {
				add(word[i : i+size])
			}
		}
	}
	for _, r := range text {
		r = unicode.ToLower(r)
		if r > 127 {
			r = fold(r)
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			token[n] = byte(r)
			n++
			continue
		}
		flush()
		if count == m.limit {
			break
		}
	}
	flush()
	if count == 0 {
		return "unknown", 0
	}
	norm := math.Sqrt(float64(count))
	for i := range x {
		x[i] /= norm
	}
	y := hidden[:m.dim]
	for j, bias := range m.biases[0] {
		y[j] = max(0, m.matrices[1].dot(x, j*m.dim, bias))
	}
	logits := input[:len(labels)]
	for j, bias := range m.biases[1] {
		logits[j] = m.matrices[2].dot(y, j*m.dim, bias)
	}
	peak := slices.Max(logits)
	var sum float64
	for _, z := range logits {
		sum += math.Exp(z - peak)
	}
	return labels[slices.Index(logits, peak)], 1 / sum
}
