package search

import (
	"strconv"
	"strings"
	"time"
)

// robots holds the robots.txt rules that apply to this crawler (RFC 9309).
type robots struct {
	rules []rule
	delay time.Duration
}

type rule struct {
	pattern string
	allow   bool
}

var disallowAll = robots{rules: []rule{{pattern: "/"}}}

// parseRobots keeps the groups naming agent, or else the groups for "*".
func parseRobots(text, agent string) robots {
	var named, wildcard robots
	foundNamed := false
	var current []*robots // the groups the following rules belong to
	inRules := true
	for _, line := range strings.Split(text, "\n") {
		line, _, _ = strings.Cut(line, "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		if key == "user-agent" {
			if inRules { // a new group starts
				current, inRules = nil, false
			}
			switch {
			case value == "*":
				current = append(current, &wildcard)
			case strings.EqualFold(value, agent):
				current, foundNamed = append(current, &named), true
			}
			continue
		}
		if key != "allow" && key != "disallow" && key != "crawl-delay" {
			continue
		}
		inRules = true
		for _, group := range current {
			if key == "crawl-delay" {
				if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds > 0 {
					group.delay = time.Duration(min(seconds, 60) * float64(time.Second))
				}
			} else if value != "" {
				group.rules = append(group.rules, rule{value, key == "allow"})
			}
		}
	}
	if foundNamed {
		return named
	}
	return wildcard
}

// allows applies the longest matching rule; allow wins a tie.
func (r robots) allows(path string) bool {
	longest, allowed := -1, true
	for _, rule := range r.rules {
		if n := len(rule.pattern); (n > longest || n == longest && rule.allow) && matches(rule.pattern, path) {
			longest, allowed = n, rule.allow
		}
	}
	return allowed
}

// matches reports whether pattern matches a prefix of path. "*" matches any run
// of characters and a final "$" anchors the end.
func matches(pattern, path string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	pattern = strings.TrimSuffix(pattern, "$")
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(path, parts[0]) {
		return false
	}
	path = path[len(parts[0]):]
	for i, part := range parts[1:] {
		if anchored && i == len(parts)-2 {
			return strings.HasSuffix(path, part)
		}
		at := strings.Index(path, part)
		if at < 0 {
			return false
		}
		path = path[at+len(part):]
	}
	return !anchored || path == ""
}
