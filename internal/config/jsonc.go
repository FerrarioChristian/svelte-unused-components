package config

// StripJSONC removes single-line (//) comments, multi-line (/* ... */) comments,
// and trailing commas before '}' or ']' from JSONC input (such as tsconfig.json
// and jsconfig.json), while preserving string literal contents verbatim.
func StripJSONC(src []byte) []byte {
	// Pass 1: strip comments while keeping strings intact.
	noComments := make([]byte, 0, len(src))
	inString := false
	i := 0
	for i < len(src) {
		ch := src[i]
		if inString {
			noComments = append(noComments, ch)
			if ch == '\\' && i+1 < len(src) {
				i++
				noComments = append(noComments, src[i])
			} else if ch == '"' {
				inString = false
			}
			i++
			continue
		}

		if ch == '"' {
			inString = true
			noComments = append(noComments, ch)
			i++
			continue
		}

		if ch == '/' && i+1 < len(src) {
			next := src[i+1]
			if next == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				continue
			}
			if next == '*' {
				i += 2
				for i < len(src) {
					if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
						i += 2
						break
					}
					if src[i] == '\n' {
						noComments = append(noComments, '\n')
					}
					i++
				}
				continue
			}
		}

		noComments = append(noComments, ch)
		i++
	}

	// Pass 2: remove trailing commas before '}' or ']'.
	out := make([]byte, 0, len(noComments))
	inString = false
	for j := 0; j < len(noComments); j++ {
		ch := noComments[j]
		if inString {
			out = append(out, ch)
			if ch == '\\' && j+1 < len(noComments) {
				j++
				out = append(out, noComments[j])
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			out = append(out, ch)
			continue
		}
		if ch == ',' {
			k := j + 1
			for k < len(noComments) && isJSONSpace(noComments[k]) {
				k++
			}
			if k < len(noComments) && (noComments[k] == '}' || noComments[k] == ']') {
				continue
			}
		}
		out = append(out, ch)
	}

	return out
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}
