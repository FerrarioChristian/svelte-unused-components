package parser

import "strings"

// ParseSvelte extracts all top-level `<script>` blocks (including both `<script module>` /
// `<script context="module">` and instance `<script>`) from a `.svelte` component and parses
// their imports, exports, dynamic imports, and `import.meta.glob` calls.
func ParseSvelte(src string) ModuleInfo {
	return parseSvelteLike(src, false)
}

// ParseSVX extracts and parses `<script>` blocks from an mdsvex `.svx` file,
// ignoring Markdown frontmatter and fenced code blocks.
func ParseSVX(src string) ModuleInfo {
	return parseSvelteLike(src, true)
}

func parseSvelteLike(src string, isMarkdown bool) ModuleInfo {
	blocks := ExtractSvelteScripts(src, isMarkdown)
	var merged ModuleInfo
	for _, block := range blocks {
		if strings.TrimSpace(block.Content) == "" {
			continue
		}
		info := ParseJSWithLineOffset(block.Content, block.StartLine)
		merged.Imports = append(merged.Imports, info.Imports...)
		merged.GlobCalls = append(merged.GlobCalls, info.GlobCalls...)
		merged.Warnings = append(merged.Warnings, info.Warnings...)
	}
	merged.IsPureBarrel = false
	merged.HasNonReExportCode = true
	return merged
}

// ExtractSvelteScripts scans a `.svelte` (or `.svx` when isMarkdown is true) document
// and returns all top-level component `<script>` blocks, ignoring HTML comments,
// `<style>` blocks, Svelte template expressions `{...}`, and scripts nested inside
// `<svelte:head>`, `<template>`, or `<noscript>`.
func ExtractSvelteScripts(src string, isMarkdown bool) []ScriptBlock {
	s := &svelteScanner{
		src:        src,
		line:       1,
		isMarkdown: isMarkdown,
	}
	return s.scan()
}

type svelteScanner struct {
	src        string
	pos        int
	line       int
	isMarkdown bool
}

func (s *svelteScanner) scan() []ScriptBlock {
	var blocks []ScriptBlock

	// In mdsvex (.svx) files, skip optional YAML frontmatter at the start of the file.
	if s.isMarkdown {
		s.skipMarkdownFrontmatter()
	}

	suppressedDepth := 0
	atLineStart := true

	for s.pos < len(s.src) {
		ch := s.src[s.pos]

		// In mdsvex (.svx), skip fenced code blocks (``` or ~~~) starting at line beginning.
		if s.isMarkdown && atLineStart && suppressedDepth == 0 {
			if s.trySkipMarkdownFence() {
				atLineStart = true
				continue
			}
		}

		if ch == '\n' {
			s.pos++
			s.line++
			atLineStart = true
			continue
		}
		if ch == '\r' {
			s.pos++
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
			atLineStart = true
			continue
		}
		if ch != ' ' && ch != '\t' {
			atLineStart = false
		}

		// Skip Svelte mustache expressions `{ ... }` (not in HTML comments or raw tags).
		if ch == '{' {
			s.skipMustacheExpr()
			continue
		}

		if ch != '<' {
			s.pos++
			continue
		}

		// HTML comment: `<!-- ... -->`
		if strings.HasPrefix(s.src[s.pos:], "<!--") {
			s.skipHTMLComment()
			continue
		}

		// Closing tag `</name>`
		if s.pos+1 < len(s.src) && s.src[s.pos+1] == '/' {
			tagName, nextPos, ok := s.peekTagName(s.pos + 2)
			if ok {
				lower := strings.ToLower(tagName)
				if isSuppressedScriptContainer(lower) && suppressedDepth > 0 {
					suppressedDepth--
				}
				s.advanceTo(nextPos)
				s.skipTagRemainder()
				continue
			}
			s.pos++
			continue
		}

		// Opening tag `<name ...>`
		tagName, afterName, ok := s.peekTagName(s.pos + 1)
		if !ok {
			s.pos++
			continue
		}

		lower := strings.ToLower(tagName)
		s.advanceTo(afterName)
		attrs, selfClosing := s.parseTagAttributes()

		switch {
		case lower == "style":
			if !selfClosing {
				s.skipRawTagBody("style")
			}
		case isSuppressedScriptContainer(lower):
			if !selfClosing {
				suppressedDepth++
			}
		case lower == "script":
			if selfClosing {
				continue
			}
			contentStart := s.pos
			startLine := s.line
			contentEnd := s.skipRawTagBody("script")
			if suppressedDepth == 0 {
				content := s.src[contentStart:contentEnd]
				block := ScriptBlock{
					Content:   content,
					Lang:      attrs["lang"],
					Src:       attrs["src"],
					IsModule:  isModuleScript(attrs),
					StartLine: startLine,
				}
				blocks = append(blocks, block)
			}
		}
	}

	return blocks
}

func isSuppressedScriptContainer(lowerTag string) bool {
	return lowerTag == "svelte:head" || lowerTag == "template" || lowerTag == "noscript"
}

func isModuleScript(attrs map[string]string) bool {
	if _, ok := attrs["module"]; ok {
		return true
	}
	return strings.EqualFold(attrs["context"], "module")
}

func (s *svelteScanner) advanceTo(newPos int) {
	for s.pos < newPos && s.pos < len(s.src) {
		if s.src[s.pos] == '\r' {
			s.pos++
			if s.pos < newPos && s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
		} else if s.src[s.pos] == '\n' {
			s.pos++
			s.line++
		} else {
			s.pos++
		}
	}
}

func (s *svelteScanner) peekTagName(start int) (string, int, bool) {
	if start >= len(s.src) || !isASCIIAlpha(s.src[start]) {
		return "", start, false
	}
	i := start + 1
	for i < len(s.src) {
		c := s.src[i]
		if isASCIIAlpha(c) || isDigit(c) || c == '-' || c == ':' || c == '_' || c == '.' {
			i++
		} else {
			break
		}
	}
	// Tag name must be followed by whitespace, '>', '/', or EOF.
	if i < len(s.src) {
		c := s.src[i]
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' && c != '>' && c != '/' {
			return "", start, false
		}
	}
	return s.src[start:i], i, true
}

// parseTagAttributes scans attributes of an opening tag until '>' or '/>'.
// Properly respects quoted attribute values (so `generics="T extends Array<string>"`
// does not end the tag prematurely) and Svelte `{expr}` attribute values.
func (s *svelteScanner) parseTagAttributes() (map[string]string, bool) {
	attrs := make(map[string]string)
	selfClosing := false

	for s.pos < len(s.src) {
		s.skipSpacesAndNewlines()
		if s.pos >= len(s.src) {
			break
		}
		ch := s.src[s.pos]
		if ch == '>' {
			s.pos++
			return attrs, selfClosing
		}
		if ch == '/' && s.pos+1 < len(s.src) && s.src[s.pos+1] == '>' {
			s.pos += 2
			return attrs, true
		}
		// Svelte shorthand attribute `{foo}` or spread `{...props}`.
		if ch == '{' {
			s.skipMustacheExpr()
			continue
		}
		// Read attribute name.
		nameStart := s.pos
		for s.pos < len(s.src) {
			c := s.src[s.pos]
			if c == '=' || c == '>' || c == '/' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				break
			}
			s.pos++
		}
		name := strings.ToLower(s.src[nameStart:s.pos])
		if name == "" {
			// Guard against unexpected character to ensure forward progress.
			s.pos++
			continue
		}

		s.skipSpacesAndNewlines()
		if s.pos < len(s.src) && s.src[s.pos] == '=' {
			s.pos++ // '='
			s.skipSpacesAndNewlines()
			val := s.readAttrValue()
			attrs[name] = val
		} else {
			// Boolean attribute (e.g., `module`).
			attrs[name] = ""
		}
	}

	return attrs, selfClosing
}

func (s *svelteScanner) readAttrValue() string {
	if s.pos >= len(s.src) {
		return ""
	}
	ch := s.src[s.pos]
	if ch == '"' || ch == '\'' {
		quote := ch
		s.pos++
		start := s.pos
		for s.pos < len(s.src) {
			c := s.src[s.pos]
			if c == quote {
				val := s.src[start:s.pos]
				s.pos++
				return val
			}
			if c == '\r' {
				s.pos++
				if s.pos < len(s.src) && s.src[s.pos] == '\n' {
					s.pos++
				}
				s.line++
				continue
			}
			if c == '\n' {
				s.line++
			}
			s.pos++
		}
		return s.src[start:s.pos]
	}
	if ch == '{' {
		start := s.pos
		s.skipMustacheExpr()
		return s.src[start:s.pos]
	}
	// Unquoted attribute value.
	start := s.pos
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '>' || c == '/' {
			break
		}
		s.pos++
	}
	return s.src[start:s.pos]
}

func (s *svelteScanner) skipTagRemainder() {
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		if c == '>' {
			s.pos++
			return
		}
		if c == '\r' {
			s.pos++
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
			continue
		}
		if c == '\n' {
			s.line++
		}
		s.pos++
	}
}

// skipRawTagBody scans until the matching closing `</tagName>` (case-insensitive)
// and returns the byte offset where the closing tag begins (the end of raw content).
func (s *svelteScanner) skipRawTagBody(tagName string) int {
	n := len(tagName)
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		if c == '<' && s.pos+2+n <= len(s.src) && s.src[s.pos+1] == '/' {
			if strings.EqualFold(s.src[s.pos+2:s.pos+2+n], tagName) {
				after := s.pos + 2 + n
				if after == len(s.src) || s.src[after] == '>' || s.src[after] == ' ' ||
					s.src[after] == '\t' || s.src[after] == '\n' || s.src[after] == '\r' {
					contentEnd := s.pos
					s.advanceTo(after)
					s.skipTagRemainder()
					return contentEnd
				}
			}
		}
		if c == '\r' {
			s.pos++
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
			continue
		}
		if c == '\n' {
			s.line++
		}
		s.pos++
	}
	return s.pos
}

func (s *svelteScanner) skipHTMLComment() {
	s.pos += 4 // skip "<!--"
	for s.pos < len(s.src) {
		if strings.HasPrefix(s.src[s.pos:], "-->") {
			s.pos += 3
			return
		}
		c := s.src[s.pos]
		if c == '\r' {
			s.pos++
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
			continue
		}
		if c == '\n' {
			s.line++
		}
		s.pos++
	}
}

// skipMustacheExpr skips a balanced `{ ... }` Svelte template expression,
// respecting JavaScript strings, template literals, and comments inside it.
func (s *svelteScanner) skipMustacheExpr() {
	if s.pos >= len(s.src) || s.src[s.pos] != '{' {
		return
	}
	s.pos++ // skip opening '{'
	depth := 1
	for s.pos < len(s.src) && depth > 0 {
		c := s.src[s.pos]
		switch c {
		case '{':
			depth++
			s.pos++
		case '}':
			depth--
			s.pos++
		case '\'', '"':
			s.skipQuotedJSString(c)
		case '`':
			s.skipTemplateLiteralInMustache()
		case '/':
			if s.pos+1 < len(s.src) && s.src[s.pos+1] == '/' {
				s.pos += 2
				for s.pos < len(s.src) && s.src[s.pos] != '\n' && s.src[s.pos] != '\r' {
					s.pos++
				}
			} else if s.pos+1 < len(s.src) && s.src[s.pos+1] == '*' {
				s.pos += 2
				for s.pos < len(s.src) {
					if s.src[s.pos] == '*' && s.pos+1 < len(s.src) && s.src[s.pos+1] == '/' {
						s.pos += 2
						break
					}
					if s.src[s.pos] == '\n' {
						s.line++
					}
					s.pos++
				}
			} else {
				s.pos++
			}
		case '\r':
			s.pos++
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
		case '\n':
			s.pos++
			s.line++
		default:
			s.pos++
		}
	}
}

func (s *svelteScanner) skipQuotedJSString(quote byte) {
	s.pos++ // opening quote
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		if c == '\\' {
			s.pos++
			if s.pos < len(s.src) {
				if s.src[s.pos] == '\n' {
					s.line++
				}
				s.pos++
			}
			continue
		}
		if c == quote {
			s.pos++
			return
		}
		if c == '\n' || c == '\r' {
			return
		}
		s.pos++
	}
}

func (s *svelteScanner) skipTemplateLiteralInMustache() {
	s.pos++ // opening '`'
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		if c == '\\' {
			s.pos++
			if s.pos < len(s.src) {
				if s.src[s.pos] == '\n' {
					s.line++
				}
				s.pos++
			}
			continue
		}
		if c == '`' {
			s.pos++
			return
		}
		if c == '$' && s.pos+1 < len(s.src) && s.src[s.pos+1] == '{' {
			s.pos++ // skip '$'
			s.skipMustacheExpr()
			continue
		}
		if c == '\r' {
			s.pos++
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
			continue
		}
		if c == '\n' {
			s.line++
		}
		s.pos++
	}
}

func (s *svelteScanner) skipSpacesAndNewlines() {
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		if c == ' ' || c == '\t' {
			s.pos++
		} else if c == '\r' {
			s.pos++
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
		} else if c == '\n' {
			s.pos++
			s.line++
		} else {
			break
		}
	}
}

func (s *svelteScanner) skipMarkdownFrontmatter() {
	if !strings.HasPrefix(s.src, "---") {
		return
	}
	after := 3
	if after < len(s.src) && s.src[after] == '\r' {
		after++
	}
	if after >= len(s.src) || s.src[after] != '\n' {
		return
	}
	s.pos = after + 1
	s.line = 2
	for s.pos < len(s.src) {
		lineStart := s.pos
		for s.pos < len(s.src) && s.src[s.pos] != '\n' && s.src[s.pos] != '\r' {
			s.pos++
		}
		lineText := strings.TrimSpace(s.src[lineStart:s.pos])
		if s.pos < len(s.src) {
			if s.src[s.pos] == '\r' {
				s.pos++
			}
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
		}
		if lineText == "---" {
			return
		}
	}
}

func (s *svelteScanner) trySkipMarkdownFence() bool {
	i := s.pos
	for i < len(s.src) && (s.src[i] == ' ' || s.src[i] == '\t') {
		i++
	}
	if i >= len(s.src) || (s.src[i] != '`' && s.src[i] != '~') {
		return false
	}
	fenceChar := s.src[i]
	count := 0
	for i < len(s.src) && s.src[i] == fenceChar {
		count++
		i++
	}
	if count < 3 {
		return false
	}
	// Consume rest of opening fence line.
	s.pos = i
	s.consumeRestOfLine()

	// Consume lines until a closing fence of at least `count` matching chars.
	for s.pos < len(s.src) {
		j := s.pos
		for j < len(s.src) && (s.src[j] == ' ' || s.src[j] == '\t') {
			j++
		}
		closeCount := 0
		for j < len(s.src) && s.src[j] == fenceChar {
			closeCount++
			j++
		}
		rest := j
		for rest < len(s.src) && (s.src[rest] == ' ' || s.src[rest] == '\t') {
			rest++
		}
		isClose := closeCount >= count && (rest == len(s.src) || s.src[rest] == '\n' || s.src[rest] == '\r')
		s.consumeRestOfLine()
		if isClose {
			return true
		}
	}
	return true
}

func (s *svelteScanner) consumeRestOfLine() {
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		if c == '\r' {
			s.pos++
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
			return
		}
		if c == '\n' {
			s.pos++
			s.line++
			return
		}
		s.pos++
	}
}
