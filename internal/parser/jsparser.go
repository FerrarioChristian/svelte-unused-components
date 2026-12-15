package parser

import "strings"

// ParseJS extracts ES/TS imports, re-exports, dynamic import() calls,
// import.meta.glob() calls, and CommonJS require() calls from JavaScript or TypeScript source.
func ParseJS(src string) ModuleInfo {
	return ParseJSWithLineOffset(src, 1)
}

// ParseJSWithLineOffset parses JavaScript/TypeScript source whose first line corresponds
// to startLine (1-based) in an enclosing file (such as a `.svelte` component).
func ParseJSWithLineOffset(src string, startLine int) ModuleInfo {
	tokens := LexJS(src, startLine)
	p := &jsParser{
		tokens: tokens,
	}
	return p.parse()
}

type localImportBinding struct {
	specifier    string
	importedName string // "default", "*", or named export
	isType       bool
	line         int
	importIdx    int // index in p.rawStaticImports
}

type rawStaticImport struct {
	spec          ImportSpec
	localBindings []string
}

type localExportRef struct {
	exportedName string
	localName    string
	isType       bool
	line         int
}

type jsParser struct {
	tokens             []Token
	pos                int
	braceDepth         int
	parenDepth         int
	bracketDepth       int
	info               ModuleInfo
	rawStaticImports   []rawStaticImport
	localBindings      map[string]localImportBinding
	localExports       []localExportRef
	hasAnyExport       bool
	hasNonReExportCode bool
}

func (p *jsParser) peek(offset int) Token {
	idx := p.pos + offset
	if idx < 0 || idx >= len(p.tokens) {
		return Token{Kind: TokEOF}
	}
	return p.tokens[idx]
}

func (p *jsParser) prev() Token {
	if p.pos <= 0 || p.pos-1 >= len(p.tokens) {
		return Token{Kind: TokEOF}
	}
	return p.tokens[p.pos-1]
}

func (p *jsParser) advance() Token {
	if p.pos >= len(p.tokens) {
		return Token{Kind: TokEOF}
	}
	tok := p.tokens[p.pos]
	p.pos++
	switch tok.Kind {
	case TokLBrace, TokTemplateHead:
		p.braceDepth++
	case TokRBrace, TokTemplateTail:
		if p.braceDepth > 0 {
			p.braceDepth--
		}
	case TokLParen:
		p.parenDepth++
	case TokRParen:
		if p.parenDepth > 0 {
			p.parenDepth--
		}
	case TokLBracket:
		p.bracketDepth++
	case TokRBracket:
		if p.bracketDepth > 0 {
			p.bracketDepth--
		}
	}
	return tok
}

func (p *jsParser) isTopLevel() bool {
	return p.braceDepth == 0 && p.parenDepth == 0 && p.bracketDepth == 0
}

func (p *jsParser) precededByDot() bool {
	prev := p.prev()
	return prev.Kind == TokDot || prev.Kind == TokQuestionDot
}

func (p *jsParser) parse() ModuleInfo {
	p.localBindings = make(map[string]localImportBinding)

	for p.pos < len(p.tokens) {
		tok := p.peek(0)

		if tok.Kind == TokSemi {
			p.advance()
			continue
		}

		if tok.Kind == TokIdent && !p.precededByDot() {
			switch tok.Value {
			case "import":
				// 1. import.meta.glob(...) / import.meta.globEager(...)
				if p.isImportMetaGlob() {
					p.hasNonReExportCode = true
					p.parseImportMetaGlob()
					continue
				}
				// 2. Dynamic import(...)
				if p.peek(1).Kind == TokLParen {
					p.hasNonReExportCode = true
					p.parseDynamicImport()
					continue
				}
				// 3. Static top-level import declaration
				if p.isTopLevel() && p.peek(1).Kind != TokDot && p.peek(1).Kind != TokColon {
					if p.tryParseStaticImport() {
						continue
					}
				}
			case "export":
				if p.isTopLevel() && p.peek(1).Kind != TokColon {
					if p.tryParseExport() {
						continue
					}
				}
			case "require":
				// CommonJS require('...')
				if p.peek(1).Kind == TokLParen && p.prev().Value != "function" {
					p.hasNonReExportCode = true
					if p.tryParseRequireCall() {
						continue
					}
				}
			}
		}

		// Allow top-level directive prologues such as `"use strict";` without disqualifying a pure barrel.
		if p.isTopLevel() && tok.Kind == TokString && (tok.Value == "use strict") &&
			(p.peek(1).Kind == TokSemi || p.peek(1).Kind == TokEOF || p.peek(1).NewlineBefore) {
			p.advance()
			continue
		}

		if p.isTopLevel() {
			p.hasNonReExportCode = true
		}
		p.advance()
	}

	p.finalizeBarrel()
	return p.info
}

// finalizeBarrel determines whether this file is a pure re-export barrel and converts
// `import X from './X'; export { X }` pairs into ReExportBindings when safe.
func (p *jsParser) finalizeBarrel() {
	p.info.HasNonReExportCode = p.hasNonReExportCode

	if p.hasNonReExportCode || !p.hasAnyExport {
		// Not a pure barrel: emit all raw static imports as normal imports.
		for _, raw := range p.rawStaticImports {
			p.info.Imports = append(p.info.Imports, raw.spec)
		}
		p.info.IsPureBarrel = false
		return
	}

	// Verify all local exports refer to imported local bindings (if not, not a pure barrel).
	if len(p.localExports) > 0 {
		for _, exp := range p.localExports {
			if _, ok := p.localBindings[exp.localName]; !ok {
				for _, raw := range p.rawStaticImports {
					p.info.Imports = append(p.info.Imports, raw.spec)
				}
				p.info.IsPureBarrel = false
				p.info.HasNonReExportCode = true
				return
			}
		}
	}

	// Track which raw static imports were completely accounted for by local re-exports.
	exportedByImportIdx := make(map[int][]ReExportBinding)
	exportedLocalNames := make(map[string]bool)
	for _, exp := range p.localExports {
		binding := p.localBindings[exp.localName]
		exportedByImportIdx[binding.importIdx] = append(exportedByImportIdx[binding.importIdx], ReExportBinding{
			ExportedName: exp.exportedName,
			ImportedName: binding.importedName,
		})
		exportedLocalNames[exp.localName] = true
	}

	for idx, raw := range p.rawStaticImports {
		if raw.spec.SideEffectOnly {
			p.info.Imports = append(p.info.Imports, raw.spec)
			continue
		}
		bindings := exportedByImportIdx[idx]
		allExported := len(raw.localBindings) > 0
		for _, localName := range raw.localBindings {
			if !exportedLocalNames[localName] {
				allExported = false
				break
			}
		}
		if allExported && len(bindings) > 0 {
			p.info.Imports = append(p.info.Imports, ImportSpec{
				Specifier: raw.spec.Specifier,
				Kind:      ImportReExport,
				IsType:    raw.spec.IsType,
				Line:      raw.spec.Line,
				ReExports: bindings,
			})
		} else {
			// Conservative fallback: keep unexported imports as static imports.
			p.info.Imports = append(p.info.Imports, raw.spec)
		}
	}

	p.info.IsPureBarrel = true
}

func (p *jsParser) isImportMetaGlob() bool {
	return p.peek(0).Kind == TokIdent && p.peek(0).Value == "import" &&
		p.peek(1).Kind == TokDot &&
		p.peek(2).Kind == TokIdent && p.peek(2).Value == "meta" &&
		p.peek(3).Kind == TokDot &&
		p.peek(4).Kind == TokIdent && (p.peek(4).Value == "glob" || p.peek(4).Value == "globEager") &&
		p.peek(5).Kind == TokLParen
}

func (p *jsParser) parseImportMetaGlob() {
	line := p.peek(0).Line
	// Consume `import`, `.`, `meta`, `.`, `glob`/`globEager`, `(`.
	for range 6 {
		p.advance()
	}

	var patterns []GlobPattern
	first := p.peek(0)
	switch first.Kind {
	case TokString, TokNoSubstTemplate:
		p.advance()
		patterns = append(patterns, parseGlobPattern(first.Value))
	case TokLBracket:
		p.advance() // '['
		for p.pos < len(p.tokens) && p.peek(0).Kind != TokRBracket {
			t := p.peek(0)
			if t.Kind == TokString || t.Kind == TokNoSubstTemplate {
				patterns = append(patterns, parseGlobPattern(t.Value))
			}
			p.advance()
		}
		if p.peek(0).Kind == TokRBracket {
			p.advance()
		}
	default:
		p.info.Warnings = append(p.info.Warnings, ParseWarning{
			Line:    line,
			Message: "import.meta.glob with non-static pattern cannot be statically resolved",
		})
	}

	if len(patterns) > 0 {
		p.info.GlobCalls = append(p.info.GlobCalls, GlobCall{
			Patterns: patterns,
			Line:     line,
		})
	}

	// Skip the rest of the argument list (e.g. `, { eager: true }`) until matching ')'.
	p.skipUntilMatchingRParen()
}

func parseGlobPattern(raw string) GlobPattern {
	if strings.HasPrefix(raw, "!") {
		return GlobPattern{Pattern: raw[1:], Negated: true}
	}
	return GlobPattern{Pattern: raw, Negated: false}
}

func (p *jsParser) parseDynamicImport() {
	line := p.peek(0).Line
	p.advance() // 'import'
	p.advance() // '('

	// Collect all tokens of the first argument (up to top-level ',' or matching ')').
	argTokens := p.collectFirstCallArgTokens()
	if len(argTokens) == 0 {
		return
	}

	extracted := p.extractDynamicExpr(argTokens, line)
	if !extracted {
		p.info.Warnings = append(p.info.Warnings, ParseWarning{
			Line:    line,
			Message: "dynamic import() with non-static specifier cannot be statically resolved",
		})
	}
}

// collectFirstCallArgTokens collects tokens belonging to the first argument of a call
// (assuming the opening '(' has already been consumed), and advances past the matching ')'.
func (p *jsParser) collectFirstCallArgTokens() []Token {
	targetParenDepth := p.parenDepth - 1
	targetBraceDepth := p.braceDepth
	targetBracketDepth := p.bracketDepth

	var argTokens []Token
	inFirstArg := true

	for p.pos < len(p.tokens) {
		tok := p.peek(0)
		if tok.Kind == TokRParen && p.parenDepth-1 == targetParenDepth &&
			p.braceDepth == targetBraceDepth && p.bracketDepth == targetBracketDepth {
			p.advance() // consume closing ')'
			return argTokens
		}
		if inFirstArg && tok.Kind == TokComma && p.parenDepth-1 == targetParenDepth &&
			p.braceDepth == targetBraceDepth && p.bracketDepth == targetBracketDepth {
			inFirstArg = false
		}
		if inFirstArg {
			argTokens = append(argTokens, tok)
		}
		p.advance()
	}
	return argTokens
}

func (p *jsParser) skipUntilMatchingRParen() {
	targetParenDepth := p.parenDepth - 1
	for p.pos < len(p.tokens) {
		tok := p.advance()
		if tok.Kind == TokRParen && p.parenDepth == targetParenDepth {
			return
		}
	}
}

// extractDynamicExpr analyzes the argument tokens of `import(expr)` and records exact imports
// or glob patterns. Returns true if at least one concrete import or pattern was extracted.
func (p *jsParser) extractDynamicExpr(tokens []Token, line int) bool {
	tokens = unwrapParens(tokens)
	if len(tokens) == 0 {
		return false
	}

	// Case 1: Single static string or no-substitution template literal.
	if len(tokens) == 1 && (tokens[0].Kind == TokString || tokens[0].Kind == TokNoSubstTemplate) {
		p.info.Imports = append(p.info.Imports, ImportSpec{
			Specifier: tokens[0].Value,
			Kind:      ImportDynamic,
			Line:      line,
			ImportAll: true,
		})
		return true
	}

	// Case 2: Ternary expression `cond ? exprA : exprB` at depth 0.
	if qIdx, cIdx := findTopLevelTernary(tokens); qIdx >= 0 && cIdx > qIdx {
		okA := p.extractDynamicExpr(tokens[qIdx+1:cIdx], line)
		okB := p.extractDynamicExpr(tokens[cIdx+1:], line)
		return okA || okB
	}

	// Case 3: Template literal with substitutions `` `./icons/${name}.svelte` ``.
	if tokens[0].Kind == TokTemplateHead && tokens[len(tokens)-1].Kind == TokTemplateTail {
		pattern := buildTemplateGlob(tokens)
		if pattern != "" && pattern != "**" {
			p.info.GlobCalls = append(p.info.GlobCalls, GlobCall{
				Patterns: []GlobPattern{{Pattern: pattern}},
				Line:     line,
			})
			return true
		}
		return false
	}

	// Case 4: String concatenation `'./icons/' + name + '.svelte'`.
	if pattern, ok := buildConcatGlob(tokens); ok {
		p.info.GlobCalls = append(p.info.GlobCalls, GlobCall{
			Patterns: []GlobPattern{{Pattern: pattern}},
			Line:     line,
		})
		return true
	}

	return false
}

func unwrapParens(tokens []Token) []Token {
	for len(tokens) >= 2 && tokens[0].Kind == TokLParen && tokens[len(tokens)-1].Kind == TokRParen {
		depth := 0
		wrapsAll := true
		for i, t := range tokens {
			if t.Kind == TokLParen {
				depth++
			} else if t.Kind == TokRParen {
				depth--
				if depth == 0 && i < len(tokens)-1 {
					wrapsAll = false
					break
				}
			}
		}
		if !wrapsAll {
			break
		}
		tokens = tokens[1 : len(tokens)-1]
	}
	return tokens
}

func findTopLevelTernary(tokens []Token) (int, int) {
	pDepth, bDepth, kDepth := 0, 0, 0
	qIdx := -1
	nestedTernary := 0
	for i, t := range tokens {
		switch t.Kind {
		case TokLParen:
			pDepth++
		case TokRParen:
			pDepth--
		case TokLBrace, TokTemplateHead:
			bDepth++
		case TokRBrace, TokTemplateTail:
			bDepth--
		case TokLBracket:
			kDepth++
		case TokRBracket:
			kDepth--
		case TokQuestion:
			if pDepth == 0 && bDepth == 0 && kDepth == 0 {
				if qIdx == -1 {
					qIdx = i
				} else {
					nestedTernary++
				}
			}
		case TokColon:
			if pDepth == 0 && bDepth == 0 && kDepth == 0 && qIdx != -1 {
				if nestedTernary == 0 {
					return qIdx, i
				}
				nestedTernary--
			}
		}
	}
	return -1, -1
}

func buildTemplateGlob(tokens []Token) string {
	var sb strings.Builder
	depth := 0
	hasStaticText := false
	for _, t := range tokens {
		switch t.Kind {
		case TokTemplateHead:
			if depth == 0 {
				if t.Value != "" {
					hasStaticText = true
					sb.WriteString(t.Value)
				}
				sb.WriteString("**")
			}
			depth++
		case TokLBrace:
			depth++
		case TokRBrace:
			if depth > 0 {
				depth--
			}
		case TokTemplateMiddle:
			if depth == 1 {
				if t.Value != "" {
					hasStaticText = true
					sb.WriteString(t.Value)
				}
				sb.WriteString("**")
			}
		case TokTemplateTail:
			depth--
			if depth == 0 {
				if t.Value != "" {
					hasStaticText = true
					sb.WriteString(t.Value)
				}
			}
		}
	}
	if !hasStaticText {
		return ""
	}
	return sb.String()
}

func buildConcatGlob(tokens []Token) (string, bool) {
	// Split on top-level '+'.
	pDepth, bDepth, kDepth := 0, 0, 0
	var parts [][]Token
	start := 0
	for i, t := range tokens {
		switch t.Kind {
		case TokLParen:
			pDepth++
		case TokRParen:
			pDepth--
		case TokLBrace, TokTemplateHead:
			bDepth++
		case TokRBrace, TokTemplateTail:
			bDepth--
		case TokLBracket:
			kDepth++
		case TokRBracket:
			kDepth--
		case TokPlus:
			if pDepth == 0 && bDepth == 0 && kDepth == 0 {
				parts = append(parts, tokens[start:i])
				start = i + 1
			}
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	parts = append(parts, tokens[start:])

	var sb strings.Builder
	hasStatic := false
	lastWild := false
	for _, part := range parts {
		part = unwrapParens(part)
		if len(part) == 1 && (part[0].Kind == TokString || part[0].Kind == TokNoSubstTemplate) {
			sb.WriteString(part[0].Value)
			if part[0].Value != "" {
				hasStatic = true
			}
			lastWild = false
		} else {
			if !lastWild {
				sb.WriteString("**")
				lastWild = true
			}
		}
	}
	if !hasStatic {
		return "", false
	}
	return sb.String(), true
}

func (p *jsParser) tryParseRequireCall() bool {
	saved := p.pos
	line := p.peek(0).Line
	p.advance() // 'require'
	p.advance() // '('

	arg := p.peek(0)
	if (arg.Kind == TokString || arg.Kind == TokNoSubstTemplate) && p.peek(1).Kind == TokRParen {
		p.advance() // string
		p.advance() // ')'
		p.info.Imports = append(p.info.Imports, ImportSpec{
			Specifier: arg.Value,
			Kind:      ImportRequire,
			Line:      line,
			ImportAll: true,
		})
		return true
	}

	// Not a static require('...') call; restore position and advance past `require` only.
	p.pos = saved
	p.parenDepth-- // undo '(' depth increment
	return false
}

func (p *jsParser) tryParseStaticImport() bool {
	saved := p.pos
	line := p.peek(0).Line
	p.advance() // consume 'import'

	// Case 1: Side-effect import `import 'spec'`
	if p.peek(0).Kind == TokString {
		spec := p.advance().Value
		p.consumeImportAttributes()
		p.rawStaticImports = append(p.rawStaticImports, rawStaticImport{
			spec: ImportSpec{
				Specifier:      spec,
				Kind:           ImportStatic,
				Line:           line,
				SideEffectOnly: true,
			},
		})
		return true
	}

	// Optional TypeScript `type` modifier (not when `type` is the default import identifier,
	// e.g. `import type from './type.svelte'` or `import type, { a } from './type'`).
	isType := false
	if p.peek(0).Kind == TokIdent && p.peek(0).Value == "type" {
		next := p.peek(1)
		if !(next.Kind == TokIdent && next.Value == "from") && next.Kind != TokComma && next.Kind != TokAssign {
			isType = true
			p.advance()
		}
	}

	// TypeScript CommonJS import: `import Foo = require('spec')`
	if p.peek(0).Kind == TokIdent && p.peek(1).Kind == TokAssign &&
		p.peek(2).Kind == TokIdent && p.peek(2).Value == "require" &&
		p.peek(3).Kind == TokLParen && p.peek(4).Kind == TokString &&
		p.peek(5).Kind == TokRParen {
		spec := p.peek(4).Value
		for range 6 {
			p.advance()
		}
		p.hasNonReExportCode = true
		p.info.Imports = append(p.info.Imports, ImportSpec{
			Specifier: spec,
			Kind:      ImportRequire,
			IsType:    isType,
			Line:      line,
			ImportAll: true,
		})
		return true
	}

	var importedNames []string
	var localNames []string
	type pendingLocal struct {
		localName    string
		importedName string
		isType       bool
	}
	var pending []pendingLocal
	importAll := false
	allNamedAreType := true
	hasNamed := false

	// Optional default import identifier
	if p.peek(0).Kind == TokIdent {
		defaultLocal := p.advance().Value
		importedNames = append(importedNames, "default")
		localNames = append(localNames, defaultLocal)
		pending = append(pending, pendingLocal{
			localName:    defaultLocal,
			importedName: "default",
			isType:       isType,
		})
		if p.peek(0).Kind == TokComma {
			p.advance()
		}
	}

	// Optional namespace import `* as NS`
	if p.peek(0).Kind == TokStar {
		p.advance() // '*'
		if p.peek(0).Kind == TokIdent && p.peek(0).Value == "as" && p.peek(1).Kind == TokIdent {
			p.advance() // 'as'
			nsLocal := p.advance().Value
			importAll = true
			localNames = append(localNames, nsLocal)
			pending = append(pending, pendingLocal{
				localName:    nsLocal,
				importedName: "*",
				isType:       isType,
			})
		} else {
			p.restore(saved)
			return false
		}
	} else if p.peek(0).Kind == TokLBrace {
		// Named imports `{ a, b as c, default as d, "x" as y, type T }`
		p.advance() // '{'
		for p.pos < len(p.tokens) && p.peek(0).Kind != TokRBrace {
			if p.peek(0).Kind == TokComma {
				p.advance()
				continue
			}

			specIsType := isType
			if p.isInlineTypeModifier() {
				specIsType = true
				p.advance() // 'type'
			}

			nameTok := p.peek(0)
			if nameTok.Kind != TokIdent && nameTok.Kind != TokString {
				p.restore(saved)
				return false
			}
			importedName := p.advance().Value
			localName := importedName

			if p.peek(0).Kind == TokIdent && p.peek(0).Value == "as" {
				p.advance() // 'as'
				if p.peek(0).Kind != TokIdent {
					p.restore(saved)
					return false
				}
				localName = p.advance().Value
			}

			hasNamed = true
			if !specIsType {
				allNamedAreType = false
			}
			importedNames = append(importedNames, importedName)
			localNames = append(localNames, localName)
			pending = append(pending, pendingLocal{
				localName:    localName,
				importedName: importedName,
				isType:       specIsType,
			})

			if p.peek(0).Kind == TokComma {
				p.advance()
			}
		}
		if p.peek(0).Kind != TokRBrace {
			p.restore(saved)
			return false
		}
		p.advance() // '}'
	}

	// Expect `from 'spec'`
	if p.peek(0).Kind != TokIdent || p.peek(0).Value != "from" || p.peek(1).Kind != TokString {
		p.restore(saved)
		return false
	}
	p.advance() // 'from'
	spec := p.advance().Value
	p.consumeImportAttributes()

	finalIsType := isType
	if !finalIsType && hasNamed && allNamedAreType && len(importedNames) > 0 && !importAll {
		// Check if there was also a value default import.
		hasValueDefault := false
		for _, pl := range pending {
			if pl.importedName == "default" && !pl.isType {
				hasValueDefault = true
				break
			}
		}
		if !hasValueDefault {
			finalIsType = true
		}
	}

	idx := len(p.rawStaticImports)
	p.rawStaticImports = append(p.rawStaticImports, rawStaticImport{
		spec: ImportSpec{
			Specifier:     spec,
			Kind:          ImportStatic,
			IsType:        finalIsType,
			Line:          line,
			ImportAll:     importAll,
			ImportedNames: importedNames,
		},
		localBindings: localNames,
	})
	for _, pl := range pending {
		p.localBindings[pl.localName] = localImportBinding{
			specifier:    spec,
			importedName: pl.importedName,
			isType:       pl.isType,
			line:         line,
			importIdx:    idx,
		}
	}
	return true
}

func (p *jsParser) tryParseExport() bool {
	saved := p.pos
	line := p.peek(0).Line
	p.advance() // consume 'export'

	// Optional TypeScript `type` modifier
	isType := false
	if p.peek(0).Kind == TokIdent && p.peek(0).Value == "type" &&
		(p.peek(1).Kind == TokLBrace || p.peek(1).Kind == TokStar) {
		isType = true
		p.advance()
	}

	// Case 1: `export * from 'spec'` or `export * as NS from 'spec'`
	if p.peek(0).Kind == TokStar {
		p.advance() // '*'
		nsName := ""
		if p.peek(0).Kind == TokIdent && p.peek(0).Value == "as" {
			p.advance()
			if p.peek(0).Kind != TokIdent && p.peek(0).Kind != TokString {
				p.restore(saved)
				return false
			}
			nsName = p.advance().Value
		}
		if p.peek(0).Kind != TokIdent || p.peek(0).Value != "from" || p.peek(1).Kind != TokString {
			p.restore(saved)
			return false
		}
		p.advance() // 'from'
		spec := p.advance().Value
		p.consumeImportAttributes()

		p.hasAnyExport = true
		if nsName != "" {
			p.info.Imports = append(p.info.Imports, ImportSpec{
				Specifier: spec,
				Kind:      ImportReExport,
				IsType:    isType,
				Line:      line,
				ReExports: []ReExportBinding{{ExportedName: nsName, ImportedName: "*"}},
			})
		} else {
			p.info.Imports = append(p.info.Imports, ImportSpec{
				Specifier: spec,
				Kind:      ImportReExport,
				IsType:    isType,
				Line:      line,
				ImportAll: true,
				ReExports: []ReExportBinding{{ExportedName: "*", ImportedName: "*"}},
			})
		}
		return true
	}

	// Case 2: `export { ... } [from 'spec']`
	if p.peek(0).Kind == TokLBrace {
		p.advance() // '{'
		type exportEntry struct {
			local    string
			exported string
			isType   bool
		}
		var entries []exportEntry
		allType := true

		for p.pos < len(p.tokens) && p.peek(0).Kind != TokRBrace {
			if p.peek(0).Kind == TokComma {
				p.advance()
				continue
			}

			specIsType := isType
			if p.isInlineTypeModifier() {
				specIsType = true
				p.advance()
			}

			nameTok := p.peek(0)
			if nameTok.Kind != TokIdent && nameTok.Kind != TokString {
				p.restore(saved)
				return false
			}
			localName := p.advance().Value
			exportedName := localName

			if p.peek(0).Kind == TokIdent && p.peek(0).Value == "as" {
				p.advance()
				if p.peek(0).Kind != TokIdent && p.peek(0).Kind != TokString {
					p.restore(saved)
					return false
				}
				exportedName = p.advance().Value
			}

			if !specIsType {
				allType = false
			}
			entries = append(entries, exportEntry{
				local:    localName,
				exported: exportedName,
				isType:   specIsType,
			})

			if p.peek(0).Kind == TokComma {
				p.advance()
			}
		}

		if p.peek(0).Kind != TokRBrace {
			p.restore(saved)
			return false
		}
		p.advance() // '}'

		// Check for `from 'spec'` -> re-export!
		if p.peek(0).Kind == TokIdent && p.peek(0).Value == "from" && p.peek(1).Kind == TokString {
			p.advance() // 'from'
			spec := p.advance().Value
			p.consumeImportAttributes()

			reExports := make([]ReExportBinding, 0, len(entries))
			for _, e := range entries {
				reExports = append(reExports, ReExportBinding{
					ExportedName: e.exported,
					ImportedName: e.local,
				})
			}

			p.hasAnyExport = true
			p.info.Imports = append(p.info.Imports, ImportSpec{
				Specifier: spec,
				Kind:      ImportReExport,
				IsType:    isType || (len(entries) > 0 && allType),
				Line:      line,
				ReExports: reExports,
			})
			return true
		}

		// Local export list `export { Foo, Bar as Baz }` (no `from`).
		p.hasAnyExport = true
		for _, e := range entries {
			p.localExports = append(p.localExports, localExportRef{
				exportedName: e.exported,
				localName:    e.local,
				isType:       e.isType,
				line:         line,
			})
		}
		return true
	}

	// Case 3: Simple `export default Ident;` (e.g. barrel forwarding a default import)
	if !isType && p.peek(0).Kind == TokIdent && p.peek(0).Value == "default" && p.peek(1).Kind == TokIdent {
		identVal := p.peek(1).Value
		if identVal != "function" && identVal != "class" && identVal != "async" && identVal != "abstract" && identVal != "interface" {
			after := p.peek(2)
			if after.Kind == TokSemi || after.Kind == TokEOF ||
				(after.NewlineBefore && after.Kind != TokLParen && after.Kind != TokDot &&
					after.Kind != TokLBracket && after.Kind != TokPlus && after.Kind != TokMinus &&
					after.Kind != TokQuestion && after.Kind != TokOtherOp) {
				p.advance() // 'default'
				p.advance() // ident
				p.hasAnyExport = true
				p.localExports = append(p.localExports, localExportRef{
					exportedName: "default",
					localName:    identVal,
					line:         line,
				})
				return true
			}
		}
	}

	// Other exports (e.g., `export const ...`, `export function ...`, `export default { ... }`).
	p.hasNonReExportCode = true
	return true
}

// isInlineTypeModifier reports whether the current `type` token inside `{ ... }`
// is a TypeScript inline type modifier (`{ type Foo }`, `{ type Foo as Bar }`, `{ type as as Bar }`)
// rather than an identifier literally named `type` (`{ type }`, `{ type as Foo }`).
func (p *jsParser) isInlineTypeModifier() bool {
	if p.peek(0).Kind != TokIdent || p.peek(0).Value != "type" {
		return false
	}
	next := p.peek(1)
	if next.Kind == TokComma || next.Kind == TokRBrace {
		return false
	}
	if next.Kind == TokIdent && next.Value == "as" {
		// `{ type as Foo }` -> identifier "type" aliased as Foo
		// `{ type as as Foo }` -> type modifier on identifier "as" aliased as Foo
		afterAs := p.peek(2)
		if afterAs.Kind == TokIdent && afterAs.Value == "as" {
			return true
		}
		return false
	}
	return next.Kind == TokIdent || next.Kind == TokString
}

// consumeImportAttributes skips optional ES import attributes (`with { ... }` / `assert { ... }`).
func (p *jsParser) consumeImportAttributes() {
	tok := p.peek(0)
	if tok.Kind == TokIdent && (tok.Value == "with" || tok.Value == "assert") && p.peek(1).Kind == TokLBrace {
		p.advance() // 'with' / 'assert'
		targetDepth := p.braceDepth
		p.advance() // '{'
		for p.pos < len(p.tokens) && p.braceDepth > targetDepth {
			p.advance()
		}
	}
}

func (p *jsParser) restore(savedPos int) {
	// Recompute depths only if restoring across braces/parens (rare: only on malformed syntax).
	p.pos = savedPos
	p.braceDepth = 0
	p.parenDepth = 0
	p.bracketDepth = 0
	for i := 0; i < savedPos && i < len(p.tokens); i++ {
		switch p.tokens[i].Kind {
		case TokLBrace, TokTemplateHead:
			p.braceDepth++
		case TokRBrace, TokTemplateTail:
			if p.braceDepth > 0 {
				p.braceDepth--
			}
		case TokLParen:
			p.parenDepth++
		case TokRParen:
			if p.parenDepth > 0 {
				p.parenDepth--
			}
		case TokLBracket:
			p.bracketDepth++
		case TokRBracket:
			if p.bracketDepth > 0 {
				p.bracketDepth--
			}
		}
	}
}
