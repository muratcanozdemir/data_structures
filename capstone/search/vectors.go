package search

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/muratcanozdemir/data_structures/capstone/hnsw"
	"github.com/muratcanozdemir/data_structures/capstone/lsm"
)

const (
	vectorKey = "vec/" // the vectors of one document, by a hash of what it says
	alikeness = 0.2    // below this cosine, two texts have nothing to do with each other
	perDoc    = 16     // stretches asked of the graph for each result wanted
)

// Embedder turns text into vectors that point alike when the texts mean alike.
// Package minilm is one. It must be safe for concurrent use.
type Embedder interface {
	Dims() int
	Query(text string) []float32
	// Document returns a vector for each stretch of a text, at least one.
	Document(title, text string) [][]float32
}

// ErrNoModel is returned by searches by meaning when the index was opened
// without a model.
var ErrNoModel = errors.New("search by meaning needs a model")

func contentHash(title, text string) string {
	sum := sha256.Sum256([]byte(title + "\x00" + text))
	return hex.EncodeToString(sum[:])
}

func packVectors(vectors [][]float32) []byte {
	var out []byte
	for _, v := range vectors {
		for _, x := range v {
			out = binary.LittleEndian.AppendUint32(out, math.Float32bits(x))
		}
	}
	return out
}

func unpackVectors(data []byte, dims int) ([][]float32, error) {
	if len(data) == 0 || len(data)%(4*dims) != 0 {
		return nil, fmt.Errorf("vectors of %d bytes do not hold %d numbers each", len(data), dims)
	}
	var out [][]float32
	for ; len(data) > 0; data = data[4*dims:] {
		v := make([]float32, dims)
		for i := range v {
			v[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[4*i:]))
		}
		out = append(out, v)
	}
	return out, nil
}

// embedDocuments adds the vectors of the documents to data. A model takes a
// second or so for each stretch of text, so those of a document that the last
// index held unchanged are taken from it, and the rest are made several at once.
func embedDocuments(data map[string][]byte, documents []Page, last *lsm.DB, model Embedder) error {
	var missing []Page
	for _, page := range documents {
		key := vectorKey + contentHash(page.Title, page.Text)
		old, ok, err := last.Get(key)
		if err != nil {
			return err
		}
		if ok && len(old)%(4*model.Dims()) == 0 {
			data[key] = old
		} else {
			missing = append(missing, page)
		}
	}
	made := make([][]byte, len(missing))
	var next atomic.Int64
	var workers sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		workers.Go(func() {
			for i := int(next.Add(1)) - 1; i < len(missing); i = int(next.Add(1)) - 1 {
				made[i] = packVectors(model.Document(missing[i].Title, missing[i].Text))
			}
		})
	}
	workers.Wait()
	for i, page := range missing {
		data[vectorKey+contentHash(page.Title, page.Text)] = made[i]
	}
	return nil
}

// ANCHOR: graph
// addVectors puts every stretch of every document in the graph, and keeps for
// each document the direction of them all together.
func (ix *Index) addVectors(texts []string) error {
	dims := ix.model.Dims()
	ix.vectors = hnsw.New(dims, 16, 200, 1)
	ix.whole = make([][]float32, len(ix.docs))
	ix.byURL = map[string]int{}
	for id, info := range ix.docs {
		data, ok, err := ix.db.Get(vectorKey + contentHash(info.Title, texts[id]))
		if err != nil || !ok {
			return errors.Join(err, errors.New("the index has no vectors: build it with the model"))
		}
		stretches, err := unpackVectors(data, dims)
		if err != nil {
			return err
		}
		ix.whole[id] = make([]float32, dims)
		for _, v := range stretches {
			ix.vectors.Add(v)
			ix.stretch = append(ix.stretch, id)
			for i, x := range v {
				ix.whole[id][i] += x
			}
		}
		ix.byURL[info.URL] = id
	}
	return nil
}

// ANCHOR_END: graph

// nearest returns the best limit documents near the vector, leaving out skip.
// A document is as near as its nearest stretch, and a hit's score is the cosine
// of the angle between that and the vector.
func (ix *Index) nearest(vector []float32, terms []string, limit, skip int) ([]Hit, error) {
	var hits []Hit
	var seen []int
	for _, r := range ix.vectors.Search(vector, limit*perDoc, max(128, limit*perDoc)) {
		doc, score := ix.stretch[r.ID], 1-float64(r.Distance)
		if len(hits) == limit || score < alikeness {
			break
		}
		if doc == skip || slices.Contains(seen, doc) {
			continue
		}
		seen = append(seen, doc)
		hit := Hit{doc: doc, Score: score}
		if err := ix.fill(&hit, terms); err != nil {
			return nil, err
		}
		hits = append(hits, hit)
	}
	return hits, nil
}

// Nearest returns the documents that mean most nearly what the query says,
// whether or not they use its words. It may miss one: the graph is searched,
// not every vector.
func (ix *Index) Nearest(query string, limit int) (_ []Hit, err error) {
	defer nearest.Time()(&err)
	if ix.model == nil {
		return nil, ErrNoModel
	}
	terms, _ := parseQuery(query)
	if len(terms) == 0 || limit <= 0 {
		return nil, nil
	}
	return ix.nearest(ix.model.Query(query), terms, limit, -1)
}

// Similar returns the documents most like the one at url; ok is false if the
// index has no such document.
func (ix *Index) Similar(url string, limit int) (hits []Hit, ok bool, err error) {
	if ix.model == nil {
		return nil, false, ErrNoModel
	}
	id, ok := ix.byURL[url]
	if !ok || limit <= 0 {
		return nil, ok, nil
	}
	hits, err = ix.nearest(ix.whole[id], nil, limit, id)
	return hits, true, err
}
