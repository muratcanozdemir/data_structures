package search

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/muratcanozdemir/data_structures/capstone/lsm"
)

const (
	docKey   = "doc/"  // docInfo
	textKey  = "text/" // body, read only to show a snippet
	termKey  = "term/" // postings
	metaKey  = "meta"
	maxToken = 64
)

type token struct {
	term       string
	start, end int // bytes in the source
}

// tokenize splits text into lowercase runs of letters and digits.
func tokenize(text string) []token {
	var out []token
	start := -1
	flush := func(end int) {
		if start >= 0 && end-start <= maxToken {
			out = append(out, token{strings.ToLower(text[start:end]), start, end})
		}
		start = -1
	}
	for i, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			if start < 0 {
				start = i
			}
		} else {
			flush(i)
		}
	}
	flush(len(text))
	return out
}

// posting says where a term occurs in one document. Positions count words; the
// title comes first, then a gap, so that no phrase spans the two.
type posting struct {
	doc       int
	positions []int
}

// Postings are sorted, so storing differences keeps most numbers to one byte.
func encodePostings(list []posting) []byte {
	out := binary.AppendUvarint(nil, uint64(len(list)))
	doc := 0
	for _, p := range list {
		out = binary.AppendUvarint(out, uint64(p.doc-doc))
		out = binary.AppendUvarint(out, uint64(len(p.positions)))
		doc = p.doc
		last := 0
		for _, position := range p.positions {
			out = binary.AppendUvarint(out, uint64(position-last))
			last = position
		}
	}
	return out
}

func decodePostings(data []byte) ([]posting, error) {
	reader := bytes.NewReader(data)
	var failure error
	next := func() int {
		v, err := binary.ReadUvarint(reader)
		failure = errors.Join(failure, err)
		return int(v)
	}
	var out []posting
	doc := 0
	for range next() {
		doc += next()
		p := posting{doc: doc}
		position := 0
		for range next() {
			position += next()
			p.positions = append(p.positions, position)
			if failure != nil {
				return nil, failure
			}
		}
		out = append(out, p)
		if failure != nil {
			return nil, failure
		}
	}
	return out, failure
}

type docInfo struct {
	URL, Title string
	TitleWords int
	Words      int // title and body
	Rank       float64
}

type indexMeta struct {
	Documents int
	Words     int
	Links     int
	Terms     map[string]int // term -> documents containing it
}

func encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	err := gob.NewEncoder(&buffer).Encode(value)
	return buffer.Bytes(), err
}

func decode(data []byte, value any) error { return gob.NewDecoder(bytes.NewReader(data)).Decode(value) }

// Build indexes the crawled pages in from, replacing the index in into at once.
// Without a model, which may be nil, the index cannot be searched by meaning.
func Build(from, into *lsm.DB, model Embedder) error {
	stored, err := from.Dump()
	if err != nil {
		return err
	}
	pages := map[string]Page{}
	alias := map[string]string{}
	for key, value := range stored {
		if address, ok := strings.CutPrefix(key, pageKey); ok {
			var page Page
			if err := decode(value, &page); err != nil {
				return err
			}
			pages[address] = page
		} else if address, ok := strings.CutPrefix(key, aliasKey); ok {
			alias[address] = string(value)
		}
	}

	// Pages with the same title and text are one document, known by the
	// first of their addresses.
	var documents []Page
	ids := map[string]int{}
	byContent := map[[32]byte]int{}
	for _, address := range slices.Sorted(maps.Keys(pages)) {
		page := pages[address]
		sum := sha256.Sum256([]byte(page.Title + "\x00" + page.Text))
		id, ok := byContent[sum]
		if !ok {
			id = len(documents)
			byContent[sum] = id
			documents = append(documents, page)
		}
		ids[address] = id
	}
	resolve := func(address string) (int, bool) {
		for range 10 { // a longer chain of redirects is a loop
			if to, ok := alias[address]; ok {
				address = to
			}
		}
		id, ok := ids[address]
		return id, ok
	}

	links := make([]map[int]bool, len(documents))
	for i := range links {
		links[i] = map[int]bool{}
	}
	for address, page := range pages { // duplicates contribute their links too
		from := ids[address]
		for _, link := range page.Links {
			if to, ok := resolve(link); ok && to != from {
				links[from][to] = true
			}
		}
	}
	graph := make([][]int, len(documents))
	meta := indexMeta{Documents: len(documents), Terms: map[string]int{}}
	for i, out := range links {
		graph[i] = slices.Sorted(maps.Keys(out))
		meta.Links += len(out)
	}
	ranks := pageRank(graph)

	data := map[string][]byte{}
	postings := map[string][]posting{}
	for id, page := range documents {
		title, body := tokenize(page.Title), tokenize(page.Text)
		positions := map[string][]int{}
		for i, t := range title {
			positions[t.term] = append(positions[t.term], i)
		}
		for i, t := range body {
			positions[t.term] = append(positions[t.term], len(title)+1+i)
		}
		for term, at := range positions {
			postings[term] = append(postings[term], posting{id, at})
		}
		info := docInfo{page.URL, page.Title, len(title), len(title) + len(body), ranks[id]}
		if data[docKey+strconv.Itoa(id)], err = encode(info); err != nil {
			return err
		}
		data[textKey+strconv.Itoa(id)] = []byte(page.Text)
		meta.Words += info.Words
	}
	for term, list := range postings {
		if utf8.ValidString(term) {
			data[termKey+term] = encodePostings(list)
			meta.Terms[term] = len(list)
		}
	}
	if data[metaKey], err = encode(meta); err != nil {
		return err
	}
	if model != nil {
		if err := embedDocuments(data, documents, into, model); err != nil {
			return err
		}
	}
	return into.Replace(data)
}
