package parser

import "strings"

// ParseHTML extracts module references from an HTML entry file (such as Vite's `index.html`).
// It detects local `<script src="...">` attributes as static imports and parses inline
// `<script type="module">` bodies for ES imports.
func ParseHTML(src string) ModuleInfo {
	blocks := ExtractHTMLScripts(src)
	var merged ModuleInfo

	for _, block := range blocks {
		if block.Src != "" {
			if !isRemoteURL(block.Src) {
				merged.Imports = append(merged.Imports, ImportSpec{
					Specifier: block.Src,
					Kind:      ImportStatic,
					Line:      block.StartLine,
					ImportAll: true,
				})
			}
			continue
		}
		if strings.TrimSpace(block.Content) != "" {
			info := ParseJSWithLineOffset(block.Content, block.StartLine)
			merged.Imports = append(merged.Imports, info.Imports...)
			merged.GlobCalls = append(merged.GlobCalls, info.GlobCalls...)
			merged.Warnings = append(merged.Warnings, info.Warnings...)
		}
	}

	merged.HasNonReExportCode = true
	return merged
}

// ExtractHTMLScripts scans an HTML document and returns all `<script>` elements
// (including those nested inside `<head>` or `<body>`), ignoring HTML comments and `<style>` blocks.
func ExtractHTMLScripts(src string) []ScriptBlock {
	s := &svelteScanner{
		src:  src,
		line: 1,
	}
	var blocks []ScriptBlock

	for s.pos < len(s.src) {
		ch := s.src[s.pos]
		if ch == '\r' {
			s.pos++
			if s.pos < len(s.src) && s.src[s.pos] == '\n' {
				s.pos++
			}
			s.line++
			continue
		}
		if ch == '\n' {
			s.pos++
			s.line++
			continue
		}
		if ch != '<' {
			s.pos++
			continue
		}
		if strings.HasPrefix(s.src[s.pos:], "<!--") {
			s.skipHTMLComment()
			continue
		}
		if s.pos+1 < len(s.src) && s.src[s.pos+1] == '/' {
			s.pos += 2
			s.skipTagRemainder()
			continue
		}

		tagLine := s.line
		tagName, afterName, ok := s.peekTagName(s.pos + 1)
		if !ok {
			s.pos++
			continue
		}
		lower := strings.ToLower(tagName)
		s.advanceTo(afterName)
		attrs, selfClosing := s.parseTagAttributes()

		switch lower {
		case "style":
			if !selfClosing {
				s.skipRawTagBody("style")
			}
		case "script":
			var content string
			contentLine := tagLine
			if !selfClosing {
				contentStart := s.pos
				contentLine = s.line
				contentEnd := s.skipRawTagBody("script")
				content = s.src[contentStart:contentEnd]
			}
			blocks = append(blocks, ScriptBlock{
				Content:   content,
				Src:       strings.TrimSpace(attrs["src"]),
				IsModule:  strings.EqualFold(strings.TrimSpace(attrs["type"]), "module"),
				StartLine: contentLine,
			})
		}
	}

	return blocks
}

func isRemoteURL(u string) bool {
	lower := strings.ToLower(strings.TrimSpace(u))
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "//") ||
		strings.HasPrefix(lower, "data:")
}
