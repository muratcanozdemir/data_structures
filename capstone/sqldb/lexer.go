package sqldb

import (
	"fmt"
	"strings"
	"unicode"
)

type token struct {
	kind byte // 'w' word, 'n' number, 's' string, 'p' punctuation, 0 end
	text string
}

func lex(input string) ([]token, error) {
	var out []token
	runes := []rune(input)
	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case unicode.IsSpace(r):
			i++
		case unicode.IsLetter(r) || r == '_':
			start := i
			for i < len(runes) && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_' || runes[i] == '.') {
				i++
			}
			out = append(out, token{'w', string(runes[start:i])})
		case unicode.IsDigit(r) || (r == '-' && i+1 < len(runes) && unicode.IsDigit(runes[i+1])):
			start := i
			for i++; i < len(runes) && unicode.IsDigit(runes[i]); i++ {
			}
			out = append(out, token{'n', string(runes[start:i])})
		case r == '\'':
			var text strings.Builder
			for i++; ; i++ {
				if i >= len(runes) {
					return nil, fmt.Errorf("unterminated string")
				}
				if runes[i] == '\'' {
					if i+1 < len(runes) && runes[i+1] == '\'' { // '' is a quote
						i++
					} else {
						break
					}
				}
				text.WriteRune(runes[i])
			}
			i++
			out = append(out, token{'s', text.String()})
		case strings.ContainsRune("<>", r) && i+1 < len(runes) && runes[i+1] == '=':
			out = append(out, token{'p', string(runes[i : i+2])})
			i += 2
		case strings.ContainsRune("(),*=<>;", r):
			out = append(out, token{'p', string(r)})
			i++
		default:
			return nil, fmt.Errorf("unexpected character %q", r)
		}
	}
	return out, nil
}
