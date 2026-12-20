package search

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/heap"
	"github.com/muratcanozdemir/data_structures/capstone/hnsw"
	"github.com/muratcanozdemir/data_structures/capstone/lsm"
	"github.com/muratcanozdemir/data_structures/capstone/trie"
)

const (
	k1         = 1.2
	b          = 0.75
	titleBoost = 3 // a word in the title counts this many times
	rankWeight = 0.5
	maxTerms   = 16
	snippetLen = 30 // words
)

// Index answers queries from a store written by Build. It is safe for
// concurrent use as long as the store is not rebuilt.
type Index struct {
	db    *lsm.DB
	meta  indexMeta
	docs  []docInfo
	terms []string
	words *trie.Trie // term -> its place in terms

	model   Embedder    // nil if searching is by keyword only
	vectors *hnsw.Index // of stretches of documents
	stretch []int       // vector ID -> document
	whole   [][]float32 // document -> the sum of its vectors
	byURL   map[string]int
}

// Open loads document details, the vocabulary and, given a model, the vectors
// Build made with it; postings and text stay in db.
func Open(db *lsm.DB, model Embedder) (*Index, error) {
	ix := &Index{db: db, words: &trie.Trie{}, model: model}
	if err := ix.load(metaKey, &ix.meta); err != nil {
		return nil, err
	}
	ix.docs = make([]docInfo, ix.meta.Documents)
	for i := range ix.docs {
		if err := ix.load(docKey+strconv.Itoa(i), &ix.docs[i]); err != nil {
			return nil, err
		}
	}
	ix.terms = slices.Sorted(maps.Keys(ix.meta.Terms))
	for i, term := range ix.terms {
		ix.words.Insert(term, i)
	}
	if model == nil {
		return ix, nil
	}
	texts := make([]string, len(ix.docs))
	for i := range texts {
		text, ok, err := db.Get(textKey + strconv.Itoa(i))
		if err != nil || !ok {
			return nil, errors.Join(err, errors.New("document text is missing"))
		}
		texts[i] = string(text)
	}
	return ix, ix.addVectors(texts)
}

func (ix *Index) load(key string, value any) error {
	data, ok, err := ix.db.Get(key)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("index has no %q: build it first", key)
	}
	return gobs.Decode(data, value)
}

// Segment is a piece of a snippet; Match marks the words searched for.
type Segment struct {
	Text  string `json:"text"`
	Match bool   `json:"match,omitempty"`
}

// Hit is one result.
type Hit struct {
	URL     string    `json:"url"`
	Title   string    `json:"title"`
	Score   float64   `json:"score"`
	Rank    float64   `json:"rank"` // PageRank times the number of pages: 1 is average
	Snippet []Segment `json:"snippet"`
	doc     int
}

// parseQuery returns the distinct words, all of which a result must contain,
// and the quoted phrases, which it must contain in order.
func parseQuery(query string) (terms []string, phrases [][]string) {
	for i, part := range strings.Split(query, `"`) {
		var words []string
		for _, t := range tokenize(part) {
			if !slices.Contains(terms, t.term) {
				if len(terms) == maxTerms {
					continue
				}
				terms = append(terms, t.term)
			}
			words = append(words, t.term)
		}
		if i%2 == 1 && len(words) > 1 {
			phrases = append(phrases, words)
		}
	}
	return terms, phrases
}

func hasPhrase(words []string, positions map[string][]int) bool {
	for _, start := range positions[words[0]] {
		i := 1
		for ; i < len(words); i++ {
			if _, ok := slices.BinarySearch(positions[words[i]], start+i); !ok {
				break
			}
		}
		if i == len(words) {
			return true
		}
	}
	return false
}

// Search returns the best limit results and how many documents matched.
func (ix *Index) Search(query string, limit int) (_ []Hit, _ int, err error) {
	defer queries.Time()(&err)
	terms, phrases := parseQuery(query)
	if len(terms) == 0 || limit <= 0 {
		return nil, 0, nil
	}
	// Start from the rarest word: no result can be outside its list.
	slices.SortFunc(terms, func(x, y string) int { return ix.meta.Terms[x] - ix.meta.Terms[y] })
	matched := map[int]map[string][]int{} // document -> term -> positions
	for i, term := range terms {
		data, ok, err := ix.db.Get(termKey + term)
		if err != nil || !ok {
			return nil, 0, err
		}
		list, err := decodePostings(data)
		if err != nil {
			return nil, 0, err
		}
		for _, p := range list {
			if i == 0 {
				matched[p.doc] = map[string][]int{term: p.positions}
			} else if found := matched[p.doc]; found != nil && len(found) == i {
				found[term] = p.positions
			}
		}
	}

	// ANCHOR: score
	n := float64(ix.meta.Documents)
	average := float64(ix.meta.Words) / n
	score := func(doc int, positions map[string][]int) float64 {
		info := ix.docs[doc]
		total := 0.0
		for term, at := range positions { // BM25
			df := float64(ix.meta.Terms[term])
			idf := math.Log(1 + (n-df+0.5)/(df+0.5))
			inTitle, _ := slices.BinarySearch(at, info.TitleWords)
			tf := float64(len(at) + (titleBoost-1)*inTitle)
			total += idf * tf * (k1 + 1) / (tf + k1*(1-b+b*float64(info.Words)/average))
		}
		// A page of average rank adds a third of a point; popularity breaks
		// ties and nudges, but does not outweigh the words.
		return total + rankWeight*math.Log(1+n*info.Rank)
	}
	// ANCHOR_END: score

	// A min-heap of the best so far: the root is the one to beat.
	worse := func(x, y Hit) bool { return x.Score < y.Score || x.Score == y.Score && x.doc > y.doc }
	best := heap.New(worse)
	total := 0
next:
	for doc, positions := range matched {
		if len(positions) < len(terms) {
			continue
		}
		for _, phrase := range phrases {
			if !hasPhrase(phrase, positions) {
				continue next
			}
		}
		total++
		best.Push(Hit{doc: doc, Score: score(doc, positions)})
		if best.Len() > limit {
			best.Pop()
		}
	}
	hits := make([]Hit, best.Len())
	for i := len(hits) - 1; i >= 0; i-- {
		hits[i], _ = best.Pop()
	}
	for i := range hits {
		if err := ix.fill(&hits[i], terms); err != nil {
			return nil, 0, err
		}
	}
	return hits, total, nil
}

// fill adds to a hit what is shown of its document.
func (ix *Index) fill(hit *Hit, terms []string) error {
	info := ix.docs[hit.doc]
	text, ok, err := ix.db.Get(textKey + strconv.Itoa(hit.doc))
	if err != nil || !ok {
		return errors.Join(err, errors.New("document text is missing"))
	}
	hit.URL, hit.Title, hit.Rank = info.URL, info.Title, info.Rank*float64(ix.meta.Documents)
	hit.Snippet = snippet(string(text), terms)
	return nil
}

// snippet picks the window of words holding the most different query terms.
func snippet(text string, terms []string) []Segment {
	words := tokenize(text)
	if len(words) == 0 {
		return nil
	}
	from, bestScore := 0, 0
	counts, distinct, total := map[string]int{}, 0, 0
	add := func(word string, by int) {
		if !slices.Contains(terms, word) {
			return
		}
		before := counts[word]
		counts[word] += by
		total += by
		if before == 0 {
			distinct++
		} else if counts[word] == 0 {
			distinct--
		}
	}
	for i, w := range words {
		add(w.term, 1)
		if i >= snippetLen {
			add(words[i-snippetLen].term, -1)
		}
		if s := distinct*1000 + total; s > bestScore {
			from, bestScore = max(0, i-snippetLen+1), s
		}
	}
	to := min(len(words), from+snippetLen)

	var out []Segment
	if from > 0 {
		out = append(out, Segment{Text: "… "})
	}
	done := words[from].start
	for _, w := range words[from:to] {
		if slices.Contains(terms, w.term) {
			if w.start > done {
				out = append(out, Segment{Text: text[done:w.start]})
			}
			out = append(out, Segment{Text: text[w.start:w.end], Match: true})
			done = w.end
		}
	}
	if end := words[to-1].end; end > done {
		out = append(out, Segment{Text: text[done:end]})
	}
	if to < len(words) {
		out = append(out, Segment{Text: " …"})
	}
	return out
}

// Suggest completes the last word of query, most widespread words first.
func (ix *Index) Suggest(query string, limit int) []string {
	words := tokenize(query)
	if len(words) == 0 || words[len(words)-1].end != len(query) {
		return nil
	}
	last := words[len(words)-1]
	worse := func(x, y int) bool {
		dx, dy := ix.meta.Terms[ix.terms[x]], ix.meta.Terms[ix.terms[y]]
		return dx < dy || dx == dy && x > y
	}
	best := heap.New(worse)
	for _, id := range ix.words.Complete(last.term, len(ix.terms)) {
		best.Push(id)
		if best.Len() > limit {
			best.Pop()
		}
	}
	out := make([]string, best.Len())
	for i := len(out) - 1; i >= 0; i-- {
		id, _ := best.Pop()
		out[i] = query[:last.start] + ix.terms[id]
	}
	return out
}
