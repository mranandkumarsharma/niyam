package fetch

import (
	"strings"
)

// Robots holds the rules from a robots.txt group that applies to us.
type Robots struct {
	rules    []rule
	allowAll bool
	denyAll  bool
}

type rule struct {
	allow   bool
	pattern string
}

// AllowAll returns rules that allow everything.
func AllowAll() *Robots { return &Robots{allowAll: true} }

// DisallowAll returns rules that forbid everything.
func DisallowAll() *Robots { return &Robots{denyAll: true} }

// ParseRobots parses robots.txt and keeps the group for agent (matched
// case-insensitively as a substring of the group's user-agent line), falling
// back to the "*" group.
func ParseRobots(txt, agent string) *Robots {
	agent = strings.ToLower(agent)
	type group struct {
		agents []string
		rules  []rule
	}
	var groups []*group
	var cur *group
	lastWasAgent := false
	for _, line := range strings.Split(txt, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		switch k {
		case "user-agent":
			if cur == nil || !lastWasAgent {
				cur = &group{}
				groups = append(groups, cur)
			}
			cur.agents = append(cur.agents, strings.ToLower(v))
			lastWasAgent = true
		case "allow", "disallow":
			lastWasAgent = false
			if cur == nil {
				continue
			}
			if v == "" {
				continue // "Disallow:" with no path allows everything
			}
			cur.rules = append(cur.rules, rule{allow: k == "allow", pattern: v})
		default:
			lastWasAgent = false
		}
	}
	var star, mine *group
	for _, g := range groups {
		for _, a := range g.agents {
			if a == "*" && star == nil {
				star = g
			} else if a != "*" && strings.Contains(agent, a) && mine == nil {
				mine = g
			}
		}
	}
	chosen := mine
	if chosen == nil {
		chosen = star
	}
	if chosen == nil {
		return AllowAll()
	}
	return &Robots{rules: chosen.rules}
}

// Allowed reports whether path (with query) may be fetched. The longest
// matching rule wins; on a tie, allow wins.
func (r *Robots) Allowed(path string) bool {
	if r.denyAll {
		return false
	}
	if r.allowAll {
		return true
	}
	best, bestAllow := -1, true
	for _, ru := range r.rules {
		if matchRobots(ru.pattern, path) {
			l := len(ru.pattern)
			if l > best || (l == best && ru.allow) {
				best, bestAllow = l, ru.allow
			}
		}
	}
	return bestAllow
}

// matchRobots supports the "*" wildcard and the "$" end anchor.
func matchRobots(pattern, path string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	if anchored {
		pattern = strings.TrimSuffix(pattern, "$")
	}
	parts := strings.Split(pattern, "*")
	pos := 0
	for i, p := range parts {
		if i == 0 {
			if !strings.HasPrefix(path, p) {
				return false
			}
			pos = len(p)
			continue
		}
		j := strings.Index(path[pos:], p)
		if j < 0 {
			return false
		}
		pos += j + len(p)
	}
	if anchored {
		last := parts[len(parts)-1]
		return strings.HasSuffix(path, last) && (len(parts) > 1 || pos == len(path))
	}
	return true
}
