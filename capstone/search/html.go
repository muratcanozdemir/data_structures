package search

import (
	"html"
	"strings"
)

// document is what the crawler keeps of an HTML page.
type document struct {
	Title, Text      string
	Base             string
	Links            []string
	NoIndex, NoLinks bool
}

// parseHTML extracts the title, visible text and links. It is a forgiving
// scanner, not a full HTML5 parser.
func parseHTML(source string) document {
	var doc document
	var text, title strings.Builder
	inTitle := false
	emit := func(s string) {
		if inTitle {
			title.WriteString(s)
		} else {
			text.WriteString(s)
		}
	}
	for i := 0; i < len(source); {
		open := strings.IndexByte(source[i:], '<')
		if open < 0 {
			emit(source[i:])
			break
		}
		emit(source[i : i+open])
		i += open
		if strings.HasPrefix(source[i:], "<!--") {
			end := strings.Index(source[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		name, attributes, closing, length := parseTag(source[i:])
		if length == 0 { // a lone '<' is ordinary text
			emit("<")
			i++
			continue
		}
		i += length
		switch name {
		case "script", "style":
			if !closing {
				i += rawTextLength(source[i:], name)
			}
		case "title":
			inTitle = !closing
		case "base":
			doc.Base = attributes["href"]
		case "a":
			if href := attributes["href"]; !closing && href != "" && !hasToken(attributes["rel"], "nofollow") {
				doc.Links = append(doc.Links, href)
			}
		case "meta":
			if strings.EqualFold(attributes["name"], "robots") {
				content := strings.ReplaceAll(attributes["content"], ",", " ")
				doc.NoIndex = doc.NoIndex || hasToken(content, "noindex") || hasToken(content, "none")
				doc.NoLinks = doc.NoLinks || hasToken(content, "nofollow") || hasToken(content, "none")
			}
		}
		if !inline[name] {
			emit(" ")
		}
	}
	doc.Title = collapse(title.String())
	doc.Text = collapse(text.String())
	return doc
}

// inline tags do not separate words.
var inline = map[string]bool{"a": true, "abbr": true, "b": true, "code": true, "em": true,
	"i": true, "mark": true, "small": true, "span": true, "strong": true, "sub": true, "sup": true, "u": true}

func collapse(s string) string { return strings.Join(strings.Fields(html.UnescapeString(s)), " ") }

func hasToken(list, want string) bool {
	for _, token := range strings.Fields(list) {
		if strings.EqualFold(token, want) {
			return true
		}
	}
	return false
}

// rawTextLength returns how far the end tag of a script or style element is.
func rawTextLength(s, name string) int {
	for i := 0; ; {
		at := strings.Index(s[i:], "</")
		if at < 0 {
			return len(s)
		}
		i += at
		if len(s) >= i+2+len(name) && strings.EqualFold(s[i+2:i+2+len(name)], name) {
			return i
		}
		i += 2
	}
}

func isLetter(c byte) bool { return c|32 >= 'a' && c|32 <= 'z' }
func isSpace(c byte) bool  { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

// parseTag reads the tag at the start of s. length is zero if there is none.
func parseTag(s string) (name string, attributes map[string]string, closing bool, length int) {
	i := 1
	if i < len(s) && s[i] == '/' {
		closing = true
		i++
	}
	if i >= len(s) || !(isLetter(s[i]) || s[i] == '!' || s[i] == '?') {
		return "", nil, false, 0
	}
	start := i
	for i < len(s) && !isSpace(s[i]) && s[i] != '>' && s[i] != '/' {
		i++
	}
	name = strings.ToLower(s[start:i])
	attributes = map[string]string{}
	for i < len(s) {
		for i < len(s) && (isSpace(s[i]) || s[i] == '/') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '>' {
			return name, attributes, closing, i + 1
		}
		start = i
		for i++; i < len(s) && !isSpace(s[i]) && s[i] != '=' && s[i] != '>' && s[i] != '/'; i++ {
		}
		key := strings.ToLower(s[start:i])
		for i < len(s) && isSpace(s[i]) {
			i++
		}
		value := ""
		if i < len(s) && s[i] == '=' {
			for i++; i < len(s) && isSpace(s[i]); i++ {
			}
			if i < len(s) && (s[i] == '"' || s[i] == '\'') {
				end := strings.IndexByte(s[i+1:], s[i])
				if end < 0 {
					return name, attributes, closing, len(s)
				}
				value, i = s[i+1:i+1+end], i+end+2
			} else {
				start = i
				for i < len(s) && !isSpace(s[i]) && s[i] != '>' {
					i++
				}
				value = s[start:i]
			}
		}
		if _, repeated := attributes[key]; !repeated {
			attributes[key] = html.UnescapeString(value)
		}
	}
	return name, attributes, closing, len(s)
}
