package parser

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TokenKind identifies the lexical category of a JavaScript/TypeScript token.
type TokenKind int

const (
	TokEOF TokenKind = iota
	TokIdent
	TokString
	TokNoSubstTemplate
	TokTemplateHead
	TokTemplateMiddle
	TokTemplateTail
	TokNumber
	TokRegex
	TokLParen      // (
	TokRParen      // )
	TokLBrace      // {
	TokRBrace      // }
	TokLBracket    // [
	TokRBracket    // ]
	TokDot         // .
	TokSpread      // ...
	TokQuestionDot // ?.
	TokSemi        // ;
	TokComma       // ,
	TokColon       // :
	TokQuestion    // ?
	TokAssign      // =
	TokArrow       // =>
	TokStar        // *
	TokPlus        // +
	TokMinus       // -
	TokSlash       // /
	TokIncDec      // ++ or --
	TokOtherOp     // all other operators
)

// Token is a single lexed JavaScript/TypeScript token.
type Token struct {
	Kind          TokenKind
	Value         string
	Line          int
	NewlineBefore bool
}

type braceKind int

const (
	braceNormal braceKind = iota
	braceTemplateExpr
)

// LexJS tokenizes JavaScript/TypeScript source into a slice of tokens (excluding comments).
// startLine is the 1-based line number of the first line of src (typically 1 for .js/.ts files,
// or the script start line for embedded Svelte <script> blocks).
func LexJS(src string, startLine int) []Token {
	if startLine <= 0 {
		startLine = 1
	}
	l := &jsLexer{
		src:  src,
		line: startLine,
	}
	// Pre-allocate conservatively to reduce slice reallocations on typical source files.
	tokens := make([]Token, 0, len(src)/8+8)
	for {
		tok := l.nextToken()
		if tok.Kind == TokEOF {
			break
		}
		tokens = append(tokens, tok)
	}
	return tokens
}

type jsLexer struct {
	src                 string
	pos                 int
	line                int
	braceStack          []braceKind
	parenControlStack   []bool
	lastParenWasControl bool
	lastToken           Token
	prevToken           Token
}

func (l *jsLexer) nextToken() Token {
	newlineBefore := false

	// Skip whitespace, shebang, and comments.
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		switch ch {
		case ' ', '\t', '\v', '\f':
			l.pos++
		case '\r':
			l.pos++
			if l.pos < len(l.src) && l.src[l.pos] == '\n' {
				l.pos++
			}
			l.line++
			newlineBefore = true
		case '\n':
			l.pos++
			l.line++
			newlineBefore = true
		case '#':
			// Handle shebang `#!...` at the very start of the file.
			if l.pos == 0 && l.pos+1 < len(l.src) && l.src[l.pos+1] == '!' {
				l.skipLineComment()
				continue
			}
			// Private class field `#foo` -> handle below as identifier or operator.
			goto scanToken
		case '/':
			if l.pos+1 < len(l.src) {
				next := l.src[l.pos+1]
				if next == '/' {
					l.pos += 2
					l.skipLineComment()
					continue
				}
				if next == '*' {
					l.pos += 2
					if l.skipBlockComment() {
						newlineBefore = true
					}
					continue
				}
			}
			goto scanToken
		default:
			// Check for Unicode whitespace (e.g., BOM U+FEFF, NBSP U+00A0, LS U+2028, PS U+2029).
			if ch >= 0x80 {
				r, size := utf8.DecodeRuneInString(l.src[l.pos:])
				if r == '\u2028' || r == '\u2029' {
					l.pos += size
					l.line++
					newlineBefore = true
					continue
				}
				if r == '\uFEFF' || unicode.IsSpace(r) {
					l.pos += size
					continue
				}
			}
			goto scanToken
		}
	}

	return Token{Kind: TokEOF, Line: l.line, NewlineBefore: newlineBefore}

scanToken:
	tokLine := l.line
	ch := l.src[l.pos]

	var tok Token

	switch {
	case ch == '\'' || ch == '"':
		tok = l.scanString(ch, tokLine)
	case ch == '`':
		tok = l.scanTemplate(true, tokLine)
	case ch == '}':
		l.pos++
		if n := len(l.braceStack); n > 0 {
			top := l.braceStack[n-1]
			l.braceStack = l.braceStack[:n-1]
			if top == braceTemplateExpr {
				tok = l.scanTemplate(false, tokLine)
				break
			}
		}
		tok = Token{Kind: TokRBrace, Value: "}", Line: tokLine}
	case ch == '{':
		l.pos++
		l.braceStack = append(l.braceStack, braceNormal)
		tok = Token{Kind: TokLBrace, Value: "{", Line: tokLine}
	case ch == '(':
		l.pos++
		isControl := l.lastToken.Kind == TokIdent && !l.prevWasPropertyAccess() &&
			(l.lastToken.Value == "if" || l.lastToken.Value == "while" ||
				l.lastToken.Value == "for" || l.lastToken.Value == "with")
		l.parenControlStack = append(l.parenControlStack, isControl)
		tok = Token{Kind: TokLParen, Value: "(", Line: tokLine}
	case ch == ')':
		l.pos++
		l.lastParenWasControl = false
		if n := len(l.parenControlStack); n > 0 {
			l.lastParenWasControl = l.parenControlStack[n-1]
			l.parenControlStack = l.parenControlStack[:n-1]
		}
		tok = Token{Kind: TokRParen, Value: ")", Line: tokLine}
	case ch == '[':
		l.pos++
		tok = Token{Kind: TokLBracket, Value: "[", Line: tokLine}
	case ch == ']':
		l.pos++
		tok = Token{Kind: TokRBracket, Value: "]", Line: tokLine}
	case ch == ';':
		l.pos++
		tok = Token{Kind: TokSemi, Value: ";", Line: tokLine}
	case ch == ',':
		l.pos++
		tok = Token{Kind: TokComma, Value: ",", Line: tokLine}
	case ch == ':':
		l.pos++
		tok = Token{Kind: TokColon, Value: ":", Line: tokLine}
	case ch == '.':
		if l.pos+2 < len(l.src) && l.src[l.pos+1] == '.' && l.src[l.pos+2] == '.' {
			l.pos += 3
			tok = Token{Kind: TokSpread, Value: "...", Line: tokLine}
		} else if l.pos+1 < len(l.src) && isDigit(l.src[l.pos+1]) {
			tok = l.scanNumber(tokLine)
		} else {
			l.pos++
			tok = Token{Kind: TokDot, Value: ".", Line: tokLine}
		}
	case ch == '?':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '.' &&
			!(l.pos+2 < len(l.src) && isDigit(l.src[l.pos+2])) {
			l.pos += 2
			tok = Token{Kind: TokQuestionDot, Value: "?.", Line: tokLine}
		} else if l.pos+1 < len(l.src) && l.src[l.pos+1] == '?' {
			if l.pos+2 < len(l.src) && l.src[l.pos+2] == '=' {
				l.pos += 3
				tok = Token{Kind: TokOtherOp, Value: "??=", Line: tokLine}
			} else {
				l.pos += 2
				tok = Token{Kind: TokOtherOp, Value: "??", Line: tokLine}
			}
		} else {
			l.pos++
			tok = Token{Kind: TokQuestion, Value: "?", Line: tokLine}
		}
	case ch == '=':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '>' {
			l.pos += 2
			tok = Token{Kind: TokArrow, Value: "=>", Line: tokLine}
		} else if l.pos+2 < len(l.src) && l.src[l.pos+1] == '=' && l.src[l.pos+2] == '=' {
			l.pos += 3
			tok = Token{Kind: TokOtherOp, Value: "===", Line: tokLine}
		} else if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
			l.pos += 2
			tok = Token{Kind: TokOtherOp, Value: "==", Line: tokLine}
		} else {
			l.pos++
			tok = Token{Kind: TokAssign, Value: "=", Line: tokLine}
		}
	case ch == '*':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '*' {
			if l.pos+2 < len(l.src) && l.src[l.pos+2] == '=' {
				l.pos += 3
				tok = Token{Kind: TokOtherOp, Value: "**=", Line: tokLine}
			} else {
				l.pos += 2
				tok = Token{Kind: TokOtherOp, Value: "**", Line: tokLine}
			}
		} else if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
			l.pos += 2
			tok = Token{Kind: TokOtherOp, Value: "*=", Line: tokLine}
		} else {
			l.pos++
			tok = Token{Kind: TokStar, Value: "*", Line: tokLine}
		}
	case ch == '+':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '+' {
			l.pos += 2
			tok = Token{Kind: TokIncDec, Value: "++", Line: tokLine}
		} else if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
			l.pos += 2
			tok = Token{Kind: TokOtherOp, Value: "+=", Line: tokLine}
		} else {
			l.pos++
			tok = Token{Kind: TokPlus, Value: "+", Line: tokLine}
		}
	case ch == '-':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '-' {
			l.pos += 2
			tok = Token{Kind: TokIncDec, Value: "--", Line: tokLine}
		} else if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
			l.pos += 2
			tok = Token{Kind: TokOtherOp, Value: "-=", Line: tokLine}
		} else {
			l.pos++
			tok = Token{Kind: TokMinus, Value: "-", Line: tokLine}
		}
	case ch == '/':
		if l.canStartRegex() {
			if regexTok, ok := l.tryScanRegex(tokLine); ok {
				tok = regexTok
				break
			}
		}
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
			l.pos += 2
			tok = Token{Kind: TokOtherOp, Value: "/=", Line: tokLine}
		} else {
			l.pos++
			tok = Token{Kind: TokSlash, Value: "/", Line: tokLine}
		}
	case isDigit(ch):
		tok = l.scanNumber(tokLine)
	case isIdentStartByte(ch) || (ch >= 0x80 && l.isUnicodeIdentStart()):
		tok = l.scanIdent(tokLine)
	case ch == '#' && l.pos+1 < len(l.src) && (isIdentStartByte(l.src[l.pos+1]) || l.src[l.pos+1] >= 0x80):
		// Private identifier `#field`
		start := l.pos
		l.pos++
		l.consumeIdentChars()
		tok = Token{Kind: TokIdent, Value: l.src[start:l.pos], Line: tokLine}
	default:
		tok = l.scanOperator(tokLine)
	}

	tok.NewlineBefore = newlineBefore
	l.prevToken = l.lastToken
	l.lastToken = tok
	return tok
}

func (l *jsLexer) prevWasPropertyAccess() bool {
	return l.prevToken.Kind == TokDot || l.prevToken.Kind == TokQuestionDot
}

func (l *jsLexer) canStartRegex() bool {
	switch l.lastToken.Kind {
	case TokEOF,
		TokLParen, TokLBracket, TokLBrace,
		TokComma, TokSemi, TokColon, TokQuestion,
		TokAssign, TokArrow, TokStar, TokPlus, TokMinus, TokSlash, TokOtherOp,
		TokSpread, TokTemplateHead, TokTemplateMiddle:
		return true
	case TokRParen:
		return l.lastParenWasControl
	case TokRBrace:
		return true
	case TokIdent:
		if l.prevWasPropertyAccess() {
			return false
		}
		switch l.lastToken.Value {
		case "return", "throw", "case", "delete", "void", "typeof",
			"yield", "await", "in", "instanceof", "of", "new",
			"else", "do", "export", "default", "extends":
			return true
		}
		return false
	default:
		return false
	}
}

func (l *jsLexer) tryScanRegex(tokLine int) (Token, bool) {
	savedPos := l.pos
	l.pos++ // skip opening '/'
	inClass := false
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '\n' || ch == '\r' {
			l.pos = savedPos
			return Token{}, false
		}
		if ch == '\\' {
			l.pos++
			if l.pos >= len(l.src) || l.src[l.pos] == '\n' || l.src[l.pos] == '\r' {
				l.pos = savedPos
				return Token{}, false
			}
			l.pos++
			continue
		}
		if ch == '[' {
			inClass = true
			l.pos++
			continue
		}
		if ch == ']' && inClass {
			inClass = false
			l.pos++
			continue
		}
		if ch == '/' && !inClass {
			l.pos++
			// Consume regex flags (e.g. g, i, m, s, u, v, y, d).
			for l.pos < len(l.src) && isASCIIAlpha(l.src[l.pos]) {
				l.pos++
			}
			return Token{Kind: TokRegex, Value: l.src[savedPos:l.pos], Line: tokLine}, true
		}
		l.pos++
	}
	l.pos = savedPos
	return Token{}, false
}

func (l *jsLexer) skipLineComment() {
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '\n' || ch == '\r' {
			return
		}
		if ch >= 0x80 {
			r, size := utf8.DecodeRuneInString(l.src[l.pos:])
			if r == '\u2028' || r == '\u2029' {
				return
			}
			l.pos += size
			continue
		}
		l.pos++
	}
}

func (l *jsLexer) skipBlockComment() bool {
	hasNewline := false
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '*' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '/' {
			l.pos += 2
			return hasNewline
		}
		if ch == '\r' {
			l.pos++
			if l.pos < len(l.src) && l.src[l.pos] == '\n' {
				l.pos++
			}
			l.line++
			hasNewline = true
			continue
		}
		if ch == '\n' {
			l.pos++
			l.line++
			hasNewline = true
			continue
		}
		l.pos++
	}
	return hasNewline
}

func (l *jsLexer) scanString(quote byte, tokLine int) Token {
	l.pos++ // skip opening quote
	var sb strings.Builder
	start := l.pos
	hasEscape := false

	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == quote {
			var val string
			if hasEscape {
				val = sb.String()
			} else {
				val = l.src[start:l.pos]
			}
			l.pos++ // skip closing quote
			return Token{Kind: TokString, Value: val, Line: tokLine}
		}
		if ch == '\n' || ch == '\r' {
			// Unterminated string literal stops at line terminator (prevents JSX text apostrophes from bleeding).
			var val string
			if hasEscape {
				val = sb.String()
			} else {
				val = l.src[start:l.pos]
			}
			return Token{Kind: TokString, Value: val, Line: tokLine}
		}
		if ch == '\\' {
			if !hasEscape {
				sb.WriteString(l.src[start:l.pos])
				hasEscape = true
			}
			l.pos++
			l.scanEscape(&sb)
			continue
		}
		if hasEscape {
			sb.WriteByte(ch)
		}
		l.pos++
	}

	var val string
	if hasEscape {
		val = sb.String()
	} else {
		val = l.src[start:l.pos]
	}
	return Token{Kind: TokString, Value: val, Line: tokLine}
}

func (l *jsLexer) scanTemplate(isStart bool, tokLine int) Token {
	if isStart {
		l.pos++ // skip opening '`'
	}
	var sb strings.Builder
	start := l.pos
	hasEscape := false

	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '`' {
			var val string
			if hasEscape {
				val = sb.String()
			} else {
				val = l.src[start:l.pos]
			}
			l.pos++ // skip closing '`'
			kind := TokNoSubstTemplate
			if !isStart {
				kind = TokTemplateTail
			}
			return Token{Kind: kind, Value: val, Line: tokLine}
		}
		if ch == '$' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '{' {
			var val string
			if hasEscape {
				val = sb.String()
			} else {
				val = l.src[start:l.pos]
			}
			l.pos += 2 // skip "${"
			l.braceStack = append(l.braceStack, braceTemplateExpr)
			kind := TokTemplateHead
			if !isStart {
				kind = TokTemplateMiddle
			}
			return Token{Kind: kind, Value: val, Line: tokLine}
		}
		if ch == '\\' {
			if !hasEscape {
				sb.WriteString(l.src[start:l.pos])
				hasEscape = true
			}
			l.pos++
			l.scanEscape(&sb)
			continue
		}
		if ch == '\r' {
			if !hasEscape {
				sb.WriteString(l.src[start:l.pos])
				hasEscape = true
			}
			l.pos++
			if l.pos < len(l.src) && l.src[l.pos] == '\n' {
				l.pos++
			}
			l.line++
			sb.WriteByte('\n')
			continue
		}
		if ch == '\n' {
			l.line++
		}
		if hasEscape {
			sb.WriteByte(ch)
		}
		l.pos++
	}

	var val string
	if hasEscape {
		val = sb.String()
	} else {
		val = l.src[start:l.pos]
	}
	kind := TokNoSubstTemplate
	if !isStart {
		kind = TokTemplateTail
	}
	return Token{Kind: kind, Value: val, Line: tokLine}
}

func (l *jsLexer) scanEscape(sb *strings.Builder) {
	if l.pos >= len(l.src) {
		return
	}
	ch := l.src[l.pos]
	l.pos++
	switch ch {
	case 'n':
		sb.WriteByte('\n')
	case 'r':
		sb.WriteByte('\r')
	case 't':
		sb.WriteByte('\t')
	case 'b':
		sb.WriteByte('\b')
	case 'f':
		sb.WriteByte('\f')
	case 'v':
		sb.WriteByte('\v')
	case '0':
		sb.WriteByte(0)
	case '\r':
		if l.pos < len(l.src) && l.src[l.pos] == '\n' {
			l.pos++
		}
		l.line++
	case '\n':
		l.line++
	case 'x':
		if l.pos+2 <= len(l.src) {
			if v, err := strconv.ParseUint(l.src[l.pos:l.pos+2], 16, 8); err == nil {
				sb.WriteRune(rune(v))
				l.pos += 2
				return
			}
		}
		sb.WriteByte('x')
	case 'u':
		if l.pos < len(l.src) && l.src[l.pos] == '{' {
			end := strings.IndexByte(l.src[l.pos+1:], '}')
			if end > 0 && end <= 8 {
				hexStr := l.src[l.pos+1 : l.pos+1+end]
				if v, err := strconv.ParseUint(hexStr, 16, 32); err == nil {
					sb.WriteRune(rune(v))
					l.pos += end + 2
					return
				}
			}
		} else if l.pos+4 <= len(l.src) {
			if v, err := strconv.ParseUint(l.src[l.pos:l.pos+4], 16, 16); err == nil {
				sb.WriteRune(rune(v))
				l.pos += 4
				return
			}
		}
		sb.WriteByte('u')
	default:
		sb.WriteByte(ch)
	}
}

func (l *jsLexer) scanNumber(tokLine int) Token {
	start := l.pos
	if l.src[l.pos] == '0' && l.pos+1 < len(l.src) {
		next := l.src[l.pos+1]
		if next == 'x' || next == 'X' || next == 'b' || next == 'B' || next == 'o' || next == 'O' {
			l.pos += 2
			for l.pos < len(l.src) && (isHexDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
				l.pos++
			}
			if l.pos < len(l.src) && l.src[l.pos] == 'n' {
				l.pos++
			}
			return Token{Kind: TokNumber, Value: l.src[start:l.pos], Line: tokLine}
		}
	}
	for l.pos < len(l.src) && (isDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
		l.pos++
	}
	if l.pos < len(l.src) && l.src[l.pos] == '.' {
		l.pos++
		for l.pos < len(l.src) && (isDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
		}
	}
	if l.pos < len(l.src) && (l.src[l.pos] == 'e' || l.src[l.pos] == 'E') {
		l.pos++
		if l.pos < len(l.src) && (l.src[l.pos] == '+' || l.src[l.pos] == '-') {
			l.pos++
		}
		for l.pos < len(l.src) && (isDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
		}
	}
	if l.pos < len(l.src) && l.src[l.pos] == 'n' {
		l.pos++
	}
	return Token{Kind: TokNumber, Value: l.src[start:l.pos], Line: tokLine}
}

func (l *jsLexer) scanIdent(tokLine int) Token {
	start := l.pos
	l.consumeIdentChars()
	return Token{Kind: TokIdent, Value: l.src[start:l.pos], Line: tokLine}
}

func (l *jsLexer) consumeIdentChars() {
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch < 0x80 {
			if isIdentPartByte(ch) {
				l.pos++
				continue
			}
			break
		}
		r, size := utf8.DecodeRuneInString(l.src[l.pos:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$' {
			l.pos += size
			continue
		}
		break
	}
}

func (l *jsLexer) isUnicodeIdentStart() bool {
	r, _ := utf8.DecodeRuneInString(l.src[l.pos:])
	return unicode.IsLetter(r) || r == '_' || r == '$'
}

func (l *jsLexer) scanOperator(tokLine int) Token {
	start := l.pos
	ch := l.src[l.pos]
	l.pos++
	if l.pos < len(l.src) {
		next := l.src[l.pos]
		switch ch {
		case '!':
			if next == '=' {
				l.pos++
				if l.pos < len(l.src) && l.src[l.pos] == '=' {
					l.pos++
				}
			}
		case '<':
			if next == '<' {
				l.pos++
				if l.pos < len(l.src) && l.src[l.pos] == '=' {
					l.pos++
				}
			} else if next == '=' {
				l.pos++
			}
		case '>':
			if next == '>' {
				l.pos++
				if l.pos < len(l.src) && l.src[l.pos] == '>' {
					l.pos++
				}
				if l.pos < len(l.src) && l.src[l.pos] == '=' {
					l.pos++
				}
			} else if next == '=' {
				l.pos++
			}
		case '&':
			if next == '&' {
				l.pos++
				if l.pos < len(l.src) && l.src[l.pos] == '=' {
					l.pos++
				}
			} else if next == '=' {
				l.pos++
			}
		case '|':
			if next == '|' {
				l.pos++
				if l.pos < len(l.src) && l.src[l.pos] == '=' {
					l.pos++
				}
			} else if next == '=' {
				l.pos++
			}
		case '%', '^':
			if next == '=' {
				l.pos++
			}
		}
	}
	return Token{Kind: TokOtherOp, Value: l.src[start:l.pos], Line: tokLine}
}

func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isHexDigit(b byte) bool {
	return isDigit(b) || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isIdentStartByte(b byte) bool {
	return isASCIIAlpha(b) || b == '_' || b == '$'
}

func isIdentPartByte(b byte) bool {
	return isIdentStartByte(b) || isDigit(b)
}
