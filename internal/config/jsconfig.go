package config

import (
	"path"
	"strings"

	"github.com/FerrarioChristian/svelte-unused-components/internal/parser"
)

// jsValue is a minimal AST representation of static object/array/string/path
// expressions extracted from `svelte.config.*` and `vite.config.*`.
type jsValueKind int

const (
	jsValUnknown jsValueKind = iota
	jsValString
	jsValObject
	jsValArray
)

type jsValue struct {
	kind   jsValueKind
	str    string
	fields map[string]jsValue
	elems  []jsValue
}

// svelteConfigData holds extracted settings from `svelte.config.{js,ts,mjs,cjs}`.
type svelteConfigData struct {
	Aliases        map[string]string
	RoutesDir      string
	LibDir         string
	ParamsDir      string
	ServiceWorker  string
	HooksClient    string
	HooksServer    string
	HooksUniversal string
}

// viteConfigData holds extracted settings from `vite.config.{js,ts,mjs,mts,cjs}`.
type viteConfigData struct {
	Aliases []viteAliasEntry
	Inputs  []string
}

type viteAliasEntry struct {
	Find        string
	Replacement string
}

// parseSvelteConfig extracts `kit.alias` and `kit.files` from a `svelte.config.*` file
// using the JS/TS lexer rather than fragile regexes.
func parseSvelteConfig(src string) svelteConfigData {
	var data svelteConfigData
	tokens := parser.LexJS(src, 1)
	objs := extractConfigObjects(tokens)

	for _, obj := range objs {
		kit, ok := obj.fields["kit"]
		if !ok || kit.kind != jsValObject {
			continue
		}
		if aliasObj, ok := kit.fields["alias"]; ok && aliasObj.kind == jsValObject {
			if data.Aliases == nil {
				data.Aliases = make(map[string]string)
			}
			for k, v := range aliasObj.fields {
				if v.kind == jsValString && v.str != "" {
					data.Aliases[k] = v.str
				}
			}
		}
		if filesObj, ok := kit.fields["files"]; ok && filesObj.kind == jsValObject {
			if v, ok := filesObj.fields["routes"]; ok && v.kind == jsValString {
				data.RoutesDir = v.str
			}
			if v, ok := filesObj.fields["lib"]; ok && v.kind == jsValString {
				data.LibDir = v.str
			}
			if v, ok := filesObj.fields["params"]; ok && v.kind == jsValString {
				data.ParamsDir = v.str
			}
			if v, ok := filesObj.fields["serviceWorker"]; ok && v.kind == jsValString {
				data.ServiceWorker = v.str
			}
			if hooksObj, ok := filesObj.fields["hooks"]; ok && hooksObj.kind == jsValObject {
				if v, ok := hooksObj.fields["client"]; ok && v.kind == jsValString {
					data.HooksClient = v.str
				}
				if v, ok := hooksObj.fields["server"]; ok && v.kind == jsValString {
					data.HooksServer = v.str
				}
				if v, ok := hooksObj.fields["universal"]; ok && v.kind == jsValString {
					data.HooksUniversal = v.str
				}
			}
		}
	}

	return data
}

// parseViteConfig extracts `resolve.alias` and `build.rollupOptions.input`
// from a `vite.config.*` file.
func parseViteConfig(src string) viteConfigData {
	var data viteConfigData
	tokens := parser.LexJS(src, 1)
	objs := extractConfigObjects(tokens)

	for _, obj := range objs {
		if resolveObj, ok := obj.fields["resolve"]; ok && resolveObj.kind == jsValObject {
			if aliasVal, ok := resolveObj.fields["alias"]; ok {
				switch aliasVal.kind {
				case jsValObject:
					for k, v := range aliasVal.fields {
						if v.kind == jsValString && v.str != "" {
							data.Aliases = append(data.Aliases, viteAliasEntry{
								Find:        k,
								Replacement: v.str,
							})
						}
					}
				case jsValArray:
					for _, elem := range aliasVal.elems {
						if elem.kind != jsValObject {
							continue
						}
						find, okF := elem.fields["find"]
						repl, okR := elem.fields["replacement"]
						if okF && okR && find.kind == jsValString && repl.kind == jsValString && find.str != "" && repl.str != "" {
							data.Aliases = append(data.Aliases, viteAliasEntry{
								Find:        find.str,
								Replacement: repl.str,
							})
						}
					}
				}
			}
		}

		if buildObj, ok := obj.fields["build"]; ok && buildObj.kind == jsValObject {
			if rollupObj, ok := buildObj.fields["rollupOptions"]; ok && rollupObj.kind == jsValObject {
				if inputVal, ok := rollupObj.fields["input"]; ok {
					switch inputVal.kind {
					case jsValString:
						if inputVal.str != "" {
							data.Inputs = append(data.Inputs, inputVal.str)
						}
					case jsValArray:
						for _, elem := range inputVal.elems {
							if elem.kind == jsValString && elem.str != "" {
								data.Inputs = append(data.Inputs, elem.str)
							}
						}
					case jsValObject:
						for _, v := range inputVal.fields {
							if v.kind == jsValString && v.str != "" {
								data.Inputs = append(data.Inputs, v.str)
							}
						}
					}
				}
			}
		}
	}

	return data
}

// extractConfigObjects finds top-level or returned object literals in JS/TS config files
// (handling `export default { ... }`, `const config = { ... }; export default config`,
// `defineConfig({ ... })`, `defineConfig(() => ({ ... }))`, and `module.exports = { ... }`).
func extractConfigObjects(tokens []parser.Token) []jsValue {
	r := &jsConfigReader{tokens: tokens}
	var objs []jsValue
	for r.pos < len(r.tokens) {
		tok := r.peek(0)
		// Parse any object literal that appears after `=`, `default`, `return`, `(`, or `=>`.
		if tok.Kind == parser.TokLBrace {
			prev := r.prev()
			if prev.Kind == parser.TokAssign || prev.Kind == parser.TokLParen ||
				prev.Kind == parser.TokArrow ||
				(prev.Kind == parser.TokIdent && (prev.Value == "default" || prev.Value == "return")) {
				val := r.parseObject()
				if val.kind == jsValObject && len(val.fields) > 0 {
					objs = append(objs, val)
				}
				continue
			}
		}
		r.pos++
	}
	return objs
}

type jsConfigReader struct {
	tokens []parser.Token
	pos    int
}

func (r *jsConfigReader) peek(offset int) parser.Token {
	idx := r.pos + offset
	if idx < 0 || idx >= len(r.tokens) {
		return parser.Token{Kind: parser.TokEOF}
	}
	return r.tokens[idx]
}

func (r *jsConfigReader) prev() parser.Token {
	if r.pos <= 0 || r.pos-1 >= len(r.tokens) {
		return parser.Token{Kind: parser.TokEOF}
	}
	return r.tokens[r.pos-1]
}

func (r *jsConfigReader) parseValue() jsValue {
	tok := r.peek(0)
	switch tok.Kind {
	case parser.TokString, parser.TokNoSubstTemplate:
		r.pos++
		return jsValue{kind: jsValString, str: tok.Value}
	case parser.TokLBrace:
		return r.parseObject()
	case parser.TokLBracket:
		return r.parseArray()
	case parser.TokIdent:
		// Recognize common path-construction helpers in vite.config / svelte.config:
		//   path.resolve(__dirname, 'src') / path.join(__dirname, './src')
		//   resolve(__dirname, 'src') / join(__dirname, 'src')
		//   fileURLToPath(new URL('./src', import.meta.url))
		//   new URL('./src', import.meta.url).pathname
		if pathVal, ok := r.tryParsePathExpr(); ok {
			return jsValue{kind: jsValString, str: pathVal}
		}
	}
	r.skipExpr()
	return jsValue{kind: jsValUnknown}
}

func (r *jsConfigReader) parseObject() jsValue {
	if r.peek(0).Kind != parser.TokLBrace {
		return jsValue{kind: jsValUnknown}
	}
	r.pos++ // '{'
	fields := make(map[string]jsValue)

	for r.pos < len(r.tokens) && r.peek(0).Kind != parser.TokRBrace {
		tok := r.peek(0)
		if tok.Kind == parser.TokComma || tok.Kind == parser.TokSemi {
			r.pos++
			continue
		}
		if tok.Kind == parser.TokSpread {
			r.pos++
			r.skipExpr()
			continue
		}

		// Property key: identifier or string literal followed by ':'.
		if (tok.Kind == parser.TokIdent || tok.Kind == parser.TokString) && r.peek(1).Kind == parser.TokColon {
			key := tok.Value
			r.pos += 2 // key, ':'
			val := r.parseValue()
			if val.kind != jsValUnknown {
				fields[key] = val
			}
			// Skip trailing TypeScript `as ...` or `satisfies ...` type assertions.
			for r.peek(0).Kind == parser.TokIdent && (r.peek(0).Value == "as" || r.peek(0).Value == "satisfies") {
				r.pos++
				r.skipExpr()
			}
			if r.peek(0).Kind == parser.TokComma {
				r.pos++
			}
			continue
		}

		// Method shorthand or shorthand property or computed key: skip safely to next comma or '}'.
		r.skipExpr()
		if r.peek(0).Kind == parser.TokComma {
			r.pos++
		}
	}

	if r.peek(0).Kind == parser.TokRBrace {
		r.pos++
	}
	return jsValue{kind: jsValObject, fields: fields}
}

func (r *jsConfigReader) parseArray() jsValue {
	if r.peek(0).Kind != parser.TokLBracket {
		return jsValue{kind: jsValUnknown}
	}
	r.pos++ // '['
	var elems []jsValue

	for r.pos < len(r.tokens) && r.peek(0).Kind != parser.TokRBracket {
		if r.peek(0).Kind == parser.TokComma {
			r.pos++
			continue
		}
		val := r.parseValue()
		if val.kind != jsValUnknown {
			elems = append(elems, val)
		}
		if r.peek(0).Kind == parser.TokComma {
			r.pos++
		}
	}
	if r.peek(0).Kind == parser.TokRBracket {
		r.pos++
	}
	return jsValue{kind: jsValArray, elems: elems}
}

func (r *jsConfigReader) tryParsePathExpr() (string, bool) {
	saved := r.pos
	tok := r.peek(0)

	// Pattern 1: `fileURLToPath(new URL('./src', import.meta.url))`
	if tok.Kind == parser.TokIdent && tok.Value == "fileURLToPath" && r.peek(1).Kind == parser.TokLParen {
		r.pos += 2
		p, ok := r.tryParseNewURL()
		if ok && r.peek(0).Kind == parser.TokRParen {
			r.pos++
			return p, true
		}
		r.pos = saved
		return "", false
	}

	// Pattern 2: `new URL('./src', import.meta.url)[.pathname]`
	if tok.Kind == parser.TokIdent && tok.Value == "new" {
		if p, ok := r.tryParseNewURL(); ok {
			if r.peek(0).Kind == parser.TokDot && r.peek(1).Kind == parser.TokIdent && r.peek(1).Value == "pathname" {
				r.pos += 2
			}
			return p, true
		}
		r.pos = saved
		return "", false
	}

	// Pattern 3: `[path.]resolve(...)` or `[path.]join(...)`
	isPathCall := false
	if tok.Kind == parser.TokIdent && (tok.Value == "resolve" || tok.Value == "join") && r.peek(1).Kind == parser.TokLParen {
		r.pos += 2
		isPathCall = true
	} else if tok.Kind == parser.TokIdent && r.peek(1).Kind == parser.TokDot &&
		r.peek(2).Kind == parser.TokIdent && (r.peek(2).Value == "resolve" || r.peek(2).Value == "join") &&
		r.peek(3).Kind == parser.TokLParen {
		r.pos += 4
		isPathCall = true
	}

	if isPathCall {
		var parts []string
		depth := 1
		for r.pos < len(r.tokens) && depth > 0 {
			t := r.peek(0)
			if t.Kind == parser.TokLParen {
				depth++
				r.pos++
				continue
			}
			if t.Kind == parser.TokRParen {
				depth--
				r.pos++
				continue
			}
			if depth == 1 {
				if t.Kind == parser.TokString || t.Kind == parser.TokNoSubstTemplate {
					parts = append(parts, t.Value)
					r.pos++
					continue
				}
				if t.Kind == parser.TokIdent && (t.Value == "__dirname" || t.Value == "process") {
					// Treat `__dirname` / `process.cwd()` as project root (empty relative prefix).
					r.pos++
					continue
				}
			}
			r.pos++
		}
		if len(parts) > 0 {
			joined := path.Clean(strings.ReplaceAll(path.Join(parts...), "\\", "/"))
			return joined, true
		}
		r.pos = saved
		return "", false
	}

	return "", false
}

func (r *jsConfigReader) tryParseNewURL() (string, bool) {
	saved := r.pos
	if r.peek(0).Kind == parser.TokIdent && r.peek(0).Value == "new" &&
		r.peek(1).Kind == parser.TokIdent && r.peek(1).Value == "URL" &&
		r.peek(2).Kind == parser.TokLParen &&
		(r.peek(3).Kind == parser.TokString || r.peek(3).Kind == parser.TokNoSubstTemplate) {
		val := r.peek(3).Value
		r.pos += 4
		depth := 1
		for r.pos < len(r.tokens) && depth > 0 {
			if r.peek(0).Kind == parser.TokLParen {
				depth++
			} else if r.peek(0).Kind == parser.TokRParen {
				depth--
			}
			r.pos++
		}
		return val, true
	}
	r.pos = saved
	return "", false
}

// skipExpr skips an arbitrary JS/TS expression up to a top-level ',', '}', ']', or ';'.
func (r *jsConfigReader) skipExpr() {
	pDepth, bDepth, kDepth := 0, 0, 0
	for r.pos < len(r.tokens) {
		tok := r.peek(0)
		if pDepth == 0 && bDepth == 0 && kDepth == 0 {
			if tok.Kind == parser.TokComma || tok.Kind == parser.TokRBrace ||
				tok.Kind == parser.TokRBracket || tok.Kind == parser.TokSemi {
				return
			}
		}
		switch tok.Kind {
		case parser.TokLParen:
			pDepth++
		case parser.TokRParen:
			if pDepth > 0 {
				pDepth--
			} else {
				return
			}
		case parser.TokLBrace, parser.TokTemplateHead:
			bDepth++
		case parser.TokRBrace, parser.TokTemplateTail:
			if bDepth > 0 {
				bDepth--
			}
		case parser.TokLBracket:
			kDepth++
		case parser.TokRBracket:
			if kDepth > 0 {
				kDepth--
			}
		}
		r.pos++
	}
}
