package search

import "slices"

const (
	fuseK     = 60 // a rank's weight is 1/(fuseK+rank): the top few count most, the tail hardly differs
	fuseDepth = 50 // how far down each list a document can earn a share
)

// fuse merges ranked lists by reciprocal rank fusion: a document scores the
// sum of 1/(fuseK+rank) over the lists that hold it. Only ranks are used, so
// BM25 scores and cosines, which share no scale, need no normalising. Where
// lists hold the same document, the hit of the earliest list is kept.
func fuse(limit int, lists ...[]Hit) []Hit {
	score := map[int]float64{}
	first := map[int]Hit{}
	for _, list := range lists {
		for rank, hit := range list[:min(len(list), fuseDepth)] {
			score[hit.doc] += 1 / float64(fuseK+rank+1)
			if _, ok := first[hit.doc]; !ok {
				first[hit.doc] = hit
			}
		}
	}
	hits := make([]Hit, 0, len(first))
	for doc, hit := range first {
		hit.Score = score[doc]
		hits = append(hits, hit)
	}
	slices.SortFunc(hits, func(x, y Hit) int {
		switch {
		case x.Score != y.Score:
			if x.Score > y.Score {
				return -1
			}
			return 1
		default:
			return x.doc - y.doc
		}
	})
	return hits[:min(len(hits), limit)]
}

// Hybrid returns the documents that rank well by words, by meaning, or best
// by both: a page that holds the query's words and means what it says beats
// one that does only either. Each hit's score is its fused score, not a BM25
// score or a cosine.
func (ix *Index) Hybrid(query string, limit int) ([]Hit, error) {
	if ix.model == nil {
		return nil, ErrNoModel
	}
	if limit <= 0 {
		return nil, nil
	}
	depth := max(limit, fuseDepth)
	words, _, err := ix.Search(query, depth)
	if err != nil {
		return nil, err
	}
	meaning, err := ix.Nearest(query, depth)
	if err != nil {
		return nil, err
	}
	return fuse(limit, words, meaning), nil
}
