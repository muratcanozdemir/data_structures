// Package minilm runs all-MiniLM-L6-v2, a small sentence transformer: it turns
// a text into 384 numbers, and texts that mean alike get vectors that point
// alike. The model was trained by others (https://sbert.net, Apache 2.0) and
// its files are not in this repository; fetch.sh downloads them. This package
// is the tokenizer and the arithmetic of a BERT encoder, on the CPU.
package minilm

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

const (
	// Dims is the length of a vector.
	Dims = 384

	heads        = 12
	headSize     = Dims / heads
	hidden       = 4 * Dims
	layers       = 6
	positions    = 512
	window       = 256 // tokens the model was trained to read at once
	maxTitle     = 32  // tokens of a title repeated in every window
	maxWindows   = 64  // of one document; the rest of a longer one is not read
	normEpsilon  = 1e-12
	headerAtMost = 1 << 20
)

// linear is y = xW + b, with W stored as one row for each number of y.
type linear struct{ weight, bias []float32 }

type norm struct{ scale, shift []float32 }

type layer struct {
	query, key, value, joined linear
	attended                  norm
	widen, narrow             linear
	done                      norm
}

// Model is safe for concurrent use.
type Model struct {
	vocabulary              map[string]int
	word, position, segment []float32
	embedded                norm
	layers                  [layers]layer
}

// Load reads model.safetensors and vocab.txt from dir. The shapes
// are those of all-MiniLM-L6-v2 and anything else is refused.
func Load(dir string) (*Model, error) {
	vocabulary, err := os.ReadFile(filepath.Join(dir, "vocab.txt"))
	if err != nil {
		return nil, err
	}
	m := &Model{vocabulary: map[string]int{}}
	lines := strings.Split(strings.TrimRight(string(vocabulary), "\n"), "\n")
	for id, piece := range lines {
		m.vocabulary[strings.TrimRight(piece, "\r")] = id
	}
	for _, special := range []string{unknown, start, end} {
		if _, ok := m.vocabulary[special]; !ok {
			return nil, fmt.Errorf("minilm: the vocabulary has no %s", special)
		}
	}

	data, err := os.ReadFile(filepath.Join(dir, "model.safetensors"))
	if err != nil {
		return nil, err
	}
	// The file is the length of a header, the header naming each tensor and
	// where it lies, then the numbers.
	if len(data) < 8 || binary.LittleEndian.Uint64(data) > min(headerAtMost, uint64(len(data)-8)) {
		return nil, errors.New("minilm: not a safetensors file")
	}
	size := 8 + int(binary.LittleEndian.Uint64(data))
	var header map[string]struct {
		Type    string `json:"dtype"`
		Shape   []int  `json:"shape"`
		Offsets [2]int `json:"data_offsets"`
	}
	if err := json.Unmarshal(data[8:size], &header); err != nil {
		return nil, fmt.Errorf("minilm: header: %w", err)
	}
	body := data[size:]
	tensor := func(name string, shape ...int) []float32 {
		t, ok := header[name]
		count := 1
		for _, n := range shape {
			count *= n
		}
		from, to := t.Offsets[0], t.Offsets[1]
		if !ok || t.Type != "F32" || fmt.Sprint(t.Shape) != fmt.Sprint(shape) ||
			from < 0 || to > len(body) || to-from != 4*count {
			err = errors.Join(err, fmt.Errorf("minilm: tensor %s is missing or not %v", name, shape))
			return nil
		}
		out := make([]float32, count)
		for i := range out {
			out[i] = math.Float32frombits(binary.LittleEndian.Uint32(body[from+4*i:]))
		}
		return out
	}
	dense := func(name string, in, out int) linear {
		return linear{tensor(name+".weight", out, in), tensor(name+".bias", out)}
	}
	normal := func(name string) norm {
		return norm{tensor(name+".weight", Dims), tensor(name+".bias", Dims)}
	}
	m.word = tensor("embeddings.word_embeddings.weight", len(lines), Dims)
	m.position = tensor("embeddings.position_embeddings.weight", positions, Dims)
	m.segment = tensor("embeddings.token_type_embeddings.weight", 2, Dims)
	m.embedded = normal("embeddings.LayerNorm")
	for i := range m.layers {
		at := fmt.Sprintf("encoder.layer.%d.", i)
		m.layers[i] = layer{
			query:    dense(at+"attention.self.query", Dims, Dims),
			key:      dense(at+"attention.self.key", Dims, Dims),
			value:    dense(at+"attention.self.value", Dims, Dims),
			joined:   dense(at+"attention.output.dense", Dims, Dims),
			attended: normal(at + "attention.output.LayerNorm"),
			widen:    dense(at+"intermediate.dense", Dims, hidden),
			narrow:   dense(at+"output.dense", hidden, Dims),
			done:     normal(at + "output.LayerNorm"),
		}
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

// Dims returns the length of a vector.
func (m *Model) Dims() int { return Dims }

// Query returns the vector of a short text, of which only the first 254 word
// pieces are read.
func (m *Model) Query(text string) []float32 {
	ids := m.tokens(text)
	return m.encode(ids[:min(len(ids), window-2)])
}

// Document returns a vector for each stretch of the text short enough to be
// read at once, each with the title in front.
func (m *Model) Document(title, text string) [][]float32 {
	head := m.tokens(title)
	head = head[:min(len(head), maxTitle)]
	rest := m.tokens(text)
	room := window - 2 - len(head)
	var out [][]float32
	for len(out) < maxWindows {
		n := min(room, len(rest))
		out = append(out, m.encode(append(head[:len(head):len(head)], rest[:n]...)))
		if rest = rest[n:]; len(rest) == 0 {
			break
		}
	}
	return out
}
