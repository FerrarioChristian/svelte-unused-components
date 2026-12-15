package config

import (
	"bufio"
	"os"
	"path"
	"strings"
)

// DefaultExcludedDirs are directory names always skipped during source file discovery.
var DefaultExcludedDirs = map[string]bool{
	"node_modules":      true,
	".git":              true,
	".hg":               true,
	".svn":              true,
	".svelte-kit":       true,
	".vercel":           true,
	".netlify":          true,
	".output":           true,
	".nuxt":             true,
	".next":             true,
	".cache":            true,
	".turbo":            true,
	"dist":              true,
	"build":             true,
	"coverage":          true,
	"vendor":            true,
	".storybook-static": true,
	"storybook-static":  true,
}

// MatchGlob matches a slash-separated path against a glob pattern supporting:
//   - `*`: any characters except `/`
//   - `**`: any characters including `/` (with `/**/` and leading `**/` matching zero or more directories)
//   - `?`: any single character except `/`
//   - `[abc]`, `[a-z]`, `[!a-z]`: character classes
//   - `{a,b,c}`: brace alternation (e.g. `**/*.{svelte,ts}`)
func MatchGlob(pattern, name string) bool {
	pattern = strings.TrimPrefix(path.Clean(strings.ReplaceAll(pattern, "\\", "/")), "./")
	name = strings.TrimPrefix(path.Clean(strings.ReplaceAll(name, "\\", "/")), "./")
	if pattern == "." {
		return name == "." || name == ""
	}
	for _, expanded := range expandBraces(pattern) {
		if matchGlobCore(expanded, name) {
			return true
		}
	}
	return false
}

// expandBraces expands top-level `{a,b,c}` groups in a glob pattern.
func expandBraces(pattern string) []string {
	openIdx := -1
	closeIdx := -1
	depth := 0
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '{':
			if depth == 0 && openIdx == -1 {
				openIdx = i
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 && openIdx != -1 {
					closeIdx = i
					goto found
				}
			}
		}
	}
found:
	if openIdx == -1 || closeIdx == -1 {
		return []string{pattern}
	}

	prefix := pattern[:openIdx]
	inner := pattern[openIdx+1 : closeIdx]
	suffix := pattern[closeIdx+1:]

	// Split inner on top-level commas.
	var parts []string
	start := 0
	d := 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '\\':
			i++
		case '{':
			d++
		case '}':
			if d > 0 {
				d--
			}
		case ',':
			if d == 0 {
				parts = append(parts, inner[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, inner[start:])
	if len(parts) <= 1 {
		return []string{pattern}
	}

	var out []string
	for _, part := range parts {
		for _, sub := range expandBraces(prefix + part + suffix) {
			out = append(out, sub)
		}
	}
	return out
}

// matchGlobCore performs memoized matching of pattern against name.
func matchGlobCore(pattern, name string) bool {
	pLen, nLen := len(pattern), len(name)
	// Use a flat memo table: 0 = unvisited, 1 = false, 2 = true.
	memo := make([]uint8, (pLen+1)*(nLen+1))

	var match func(pi, ni int) bool
	match = func(pi, ni int) bool {
		idx := pi*(nLen+1) + ni
		if memo[idx] != 0 {
			return memo[idx] == 2
		}

		res := false
		switch {
		case pi == pLen && ni == nLen:
			res = true
		case pi == pLen:
			res = false
		case pi+2 < pLen && pattern[pi] == '*' && pattern[pi+1] == '*' && pattern[pi+2] == '/':
			// Leading or inline `**/` matches zero or more complete directory segments.
			if match(pi+3, ni) {
				res = true
			} else if slashIdx := strings.IndexByte(name[ni:], '/'); slashIdx >= 0 {
				res = match(pi, ni+slashIdx+1)
			}
		case pi+1 < pLen && pattern[pi] == '*' && pattern[pi+1] == '*':
			// `**` (at end or followed by non-slash such as `**.svelte`): matches zero or more of ANY char.
			if match(pi+2, ni) {
				res = true
			} else if ni < nLen {
				res = match(pi, ni+1)
			}
		case pattern[pi] == '/' && pi+3 < pLen && pattern[pi+1] == '*' && pattern[pi+2] == '*' && pattern[pi+3] == '/':
			// `/**/` matches either a single `/` (zero directories) or `/.../` (one or more directories).
			if ni < nLen && name[ni] == '/' {
				res = match(pi+4, ni+1) || match(pi+1, ni+1)
			}
		case pattern[pi] == '/' && pi+3 == pLen && pattern[pi+1] == '*' && pattern[pi+2] == '*':
			// Trailing `/**` matches everything inside the directory (or the directory itself).
			if ni == nLen {
				res = true
			} else if name[ni] == '/' {
				res = true
			}
		case pattern[pi] == '*':
			// Single `*` matches zero or more non-`/` characters.
			if match(pi+1, ni) {
				res = true
			} else if ni < nLen && name[ni] != '/' {
				res = match(pi, ni+1)
			}
		case pattern[pi] == '?':
			if ni < nLen && name[ni] != '/' {
				res = match(pi+1, ni+1)
			}
		case pattern[pi] == '[':
			if ni < nLen && name[ni] != '/' {
				matched, nextPI := matchCharClass(pattern, pi, name[ni])
				if matched {
					res = match(nextPI, ni+1)
				}
			}
		case pattern[pi] == '\\' && pi+1 < pLen:
			if ni < nLen && pattern[pi+1] == name[ni] {
				res = match(pi+2, ni+1)
			}
		default:
			if ni < nLen && pattern[pi] == name[ni] {
				res = match(pi+1, ni+1)
			}
		}

		if res {
			memo[idx] = 2
		} else {
			memo[idx] = 1
		}
		return res
	}

	return match(0, 0)
}

func matchCharClass(pattern string, pi int, ch byte) (bool, int) {
	i := pi + 1
	if i >= len(pattern) {
		return false, pi + 1
	}
	negated := false
	if pattern[i] == '!' || pattern[i] == '^' {
		negated = true
		i++
	}
	matched := false
	first := true
	for i < len(pattern) {
		if pattern[i] == ']' && !first {
			if negated {
				matched = !matched
			}
			return matched, i + 1
		}
		first = false
		lo := pattern[i]
		if lo == '\\' && i+1 < len(pattern) {
			i++
			lo = pattern[i]
		}
		if i+2 < len(pattern) && pattern[i+1] == '-' && pattern[i+2] != ']' {
			hi := pattern[i+2]
			i += 3
			if ch >= lo && ch <= hi {
				matched = true
			}
		} else {
			i++
			if ch == lo {
				matched = true
			}
		}
	}
	// Unclosed '[' treated literally.
	return ch == '[', pi + 1
}

// IgnoreRule represents a single gitignore-style pattern rule.
type IgnoreRule struct {
	Pattern  string
	Negated  bool
	DirOnly  bool
	Anchored bool
	HasSlash bool
}

// IgnoreMatcher evaluates an ordered list of gitignore-style rules.
type IgnoreMatcher struct {
	rules []IgnoreRule
}

// NewIgnoreMatcher creates an IgnoreMatcher from a slice of pattern strings.
func NewIgnoreMatcher(patterns []string) *IgnoreMatcher {
	m := &IgnoreMatcher{}
	for _, p := range patterns {
		m.AddPattern(p)
	}
	return m
}

// LoadIgnoreFile reads patterns from a file (one per line, ignoring blank lines and `#` comments).
func (m *IgnoreMatcher) LoadFile(filePath string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		m.AddPattern(scanner.Text())
	}
	return scanner.Err()
}

// AddPattern parses and appends a single gitignore-style pattern.
func (m *IgnoreMatcher) AddPattern(raw string) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, "#") {
		return
	}
	rule := IgnoreRule{}
	if strings.HasPrefix(line, "!") {
		rule.Negated = true
		line = line[1:]
	}
	line = strings.ReplaceAll(line, "\\", "/")
	if strings.HasSuffix(line, "/") {
		rule.DirOnly = true
		line = strings.TrimSuffix(line, "/")
	}
	if strings.HasPrefix(line, "/") {
		rule.Anchored = true
		line = strings.TrimPrefix(line, "/")
	}
	line = strings.TrimPrefix(line, "./")
	if line == "" {
		return
	}
	if strings.Contains(line, "/") {
		rule.HasSlash = true
	}
	rule.Pattern = line
	m.rules = append(m.rules, rule)
}

// Match reports whether relPath (slash-separated, relative to project root) is ignored.
func (m *IgnoreMatcher) Match(relPath string, isDir bool) bool {
	if m == nil || len(m.rules) == 0 {
		return false
	}
	relPath = strings.TrimPrefix(path.Clean(strings.ReplaceAll(relPath, "\\", "/")), "./")
	if relPath == "." || relPath == "" {
		return false
	}

	ignored := false
	for _, r := range m.rules {
		if r.matches(relPath, isDir) {
			ignored = !r.Negated
		}
	}
	return ignored
}

func (r IgnoreRule) matches(relPath string, isDir bool) bool {
	if r.DirOnly && !isDir {
		// Also match files inside an ignored directory (e.g. rule "legacy/" matches "legacy/Foo.svelte").
		if r.Anchored || r.HasSlash {
			return MatchGlob(r.Pattern+"/**", relPath)
		}
		return MatchGlob("**/"+r.Pattern+"/**", relPath)
	}

	if r.Anchored || r.HasSlash {
		if MatchGlob(r.Pattern, relPath) {
			return true
		}
		// A directory rule like "src/legacy" also ignores everything under "src/legacy/**".
		return MatchGlob(r.Pattern+"/**", relPath)
	}

	// Unanchored pattern without slash (e.g., "*.bak", "OldComp.svelte", "legacy"):
	// matches basename at any depth or any directory component along relPath.
	base := path.Base(relPath)
	if MatchGlob(r.Pattern, base) {
		return true
	}
	if MatchGlob("**/"+r.Pattern+"/**", relPath) {
		return true
	}
	return false
}
