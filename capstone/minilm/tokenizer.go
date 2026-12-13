package minilm

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	unknown   = "[UNK]"
	start     = "[CLS]"
	end       = "[SEP]"
	maxLetter = 100 // a longer word is unknown
)

var unaccent = func() map[rune]rune {
	out := map[rune]rune{}
	to := []rune(plain)
	for i, from := range []rune(accented) {
		out[from] = to[i]
	}
	return out
}()

// words splits text as BERT does before looking words up: lower case, no
// accents, and each punctuation mark or Chinese character on its own.
func words(text string) []string {
	var out []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			out = append(out, word.String())
			word.Reset()
		}
	}
	for _, r := range text {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r' || unicode.Is(unicode.Zs, r):
			flush()
			continue
		case r == utf8.RuneError || unicode.Is(unicode.C, r):
			continue
		}
		r = unicode.ToLower(r)
		if base, ok := unaccent[r]; ok {
			r = base
		}
		switch {
		case unicode.Is(unicode.Mn, r):
		case isPunctuation(r) || unicode.Is(unicode.Han, r):
			flush()
			out = append(out, string(r))
		default:
			word.WriteRune(r)
		}
	}
	flush()
	return out
}

// BERT counts every ASCII symbol as punctuation, such as $ and ^.
func isPunctuation(r rune) bool {
	if r < utf8.RuneSelf {
		return r > ' ' && r < 127 && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}
	return unicode.IsPunct(r)
}

// ANCHOR: wordpiece
// pieces cuts a word into the longest parts the vocabulary has, from the left.
// Parts after the first are listed there with ## in front.
func pieces(vocabulary map[string]int, word string) []int {
	letters := []rune(word)
	if len(letters) > maxLetter {
		return []int{vocabulary[unknown]}
	}
	var out []int
	for from := 0; from < len(letters); {
		to, id, found := len(letters), 0, false
		for ; to > from && !found; to-- {
			piece := string(letters[from:to])
			if from > 0 {
				piece = "##" + piece
			}
			id, found = vocabulary[piece]
		}
		if !found {
			return []int{vocabulary[unknown]}
		}
		out = append(out, id)
		from = to + 1
	}
	return out
}

// ANCHOR_END: wordpiece

// tokens returns the IDs of the text's word pieces.
func (m *Model) tokens(text string) []int {
	var out []int
	for _, word := range words(text) {
		out = append(out, pieces(m.vocabulary, word)...)
	}
	return out
}
