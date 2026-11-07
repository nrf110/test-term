package bun

import "strings"

// runsBunTests recognizes simple shell commands, not mentions inside arguments.
// Quotes and escapes are kept in words so only literal bun/test command names
// match, while assignment values may contain arbitrary quoted text.
func runsBunTests(source string) bool {
	var words []string
	matches := func() bool {
		i := 0
		for i < len(words) && shellAssignment(words[i]) {
			i++
		}
		if i < len(words) && words[i] == "env" {
			i++
			for i < len(words) && shellAssignment(words[i]) {
				i++
			}
		}
		return i+1 < len(words) && words[i] == "bun" && words[i+1] == "test"
	}
	for i := 0; i < len(source); {
		c := source[i]
		if c == '\\' && i+1 < len(source) && source[i+1] == '\n' {
			i += 2
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if c == '#' {
			for i < len(source) && source[i] != '\n' {
				i++
			}
			continue
		}
		if c == ';' || c == '\n' || i+1 < len(source) && (source[i:i+2] == "&&" || source[i:i+2] == "||") {
			if matches() {
				return true
			}
			words = words[:0]
			if c == '&' || c == '|' {
				i++
			}
			i++
			continue
		}
		// Single pipes, redirects, and grouping are outside the supported command
		// prefix grammar. Keep them as words, rather than inventing a boundary.
		if strings.ContainsRune("|&()<>", rune(c)) {
			words = append(words, source[i:i+1])
			i++
			continue
		}
		var word strings.Builder
		var quote byte
		for i < len(source) {
			c = source[i]
			if quote == 0 && strings.ContainsRune(" \t\r\n;&|()<>", rune(c)) {
				break
			}
			if c == '\\' && quote != '\'' && i+1 < len(source) {
				if source[i+1] != '\n' {
					word.WriteString(source[i : i+2])
				}
				i += 2
				continue
			}
			if c == '\'' || c == '"' {
				if quote == 0 {
					quote = c
				} else if quote == c {
					quote = 0
				}
			}
			word.WriteByte(c)
			i++
		}
		if quote != 0 {
			return false
		}
		words = append(words, word.String())
	}
	return matches()
}

func shellAssignment(word string) bool {
	for i := range len(word) {
		if word[i] == '=' {
			return i > 0
		}
		if !(word[i] >= 'a' && word[i] <= 'z' || word[i] >= 'A' && word[i] <= 'Z' || word[i] == '_' || i > 0 && word[i] >= '0' && word[i] <= '9') {
			return false
		}
	}
	return false
}

type evidenceToken struct {
	kind byte // identifier, string, punctuation, or opaque literal
	text string
}

// importsBunTests works on lexical tokens, so comments can separate tokens but
// strings, templates, and regular expressions cannot supply executable syntax.
func importsBunTests(source string) bool {
	tokens := moduleEvidenceTokens(source)
	for i, token := range tokens {
		if token.kind != 'i' || token.text != "import" && token.text != "export" && token.text != "require" {
			continue
		}
		if i > 0 && (tokens[i-1].text == "." || tokens[i-1].text == "?.") {
			continue
		}
		j := i + 1
		isModule := func(index int) bool {
			return index < len(tokens) && tokens[index].kind == 's' && tokens[index].text == "bun:test"
		}
		if token.text != "export" && j+2 < len(tokens) && tokens[j].text == "(" && isModule(j+1) {
			end := j + 2
			if tokens[end].text == "," {
				end++
			}
			if end < len(tokens) && tokens[end].text == ")" {
				return true
			}
		}
		if token.text == "require" {
			continue
		}
		if token.text == "import" && isModule(j) {
			return true
		}
		if j+1 < len(tokens) && tokens[j].text == "type" && tokens[j+1].text != "from" {
			j++
		}
		if token.text == "import" && j < len(tokens) && tokens[j].kind == 'i' {
			j++ // default binding
			if j < len(tokens) && tokens[j].text == "," {
				j++
			}
		}
		if j < len(tokens) && tokens[j].text == "*" {
			j++
			if j+1 < len(tokens) && tokens[j].text == "as" && tokens[j+1].kind == 'i' {
				j += 2
			}
		} else if j < len(tokens) && tokens[j].text == "{" {
			j++
			for j < len(tokens) && (tokens[j].kind == 'i' || tokens[j].kind == 's' || tokens[j].text == ",") {
				j++
			}
			if j >= len(tokens) || tokens[j].text != "}" {
				continue
			}
			j++
		}
		if j < len(tokens) && tokens[j].text == "from" && isModule(j+1) {
			return true
		}
	}
	return false
}

func identifierStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$' || c >= 128
}

func identifierPart(c byte) bool {
	return identifierStart(c) || c >= '0' && c <= '9'
}

func moduleEvidenceTokens(source string) []evidenceToken {
	tokens, _, _ := scanModuleEvidence(source, false)
	return tokens
}

// Template and JSX text are opaque, but their expression containers contain
// executable code. Separate their tokens so syntax cannot bridge literals.
func scanModuleEvidence(source string, stopAtBrace bool) ([]evidenceToken, int, bool) {
	var tokens []evidenceToken
	var controlParens []bool
	canStartRegexp := true
	braceDepth := 0
	for i := 0; i < len(source); {
		c := source[i]
		if strings.ContainsRune(" \t\r\n\v\f", rune(c)) {
			i++
			continue
		}
		if c == '/' && i+1 < len(source) && source[i+1] == '/' {
			i += 2
			for i < len(source) && source[i] != '\n' && source[i] != '\r' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(source) && source[i+1] == '*' {
			end := strings.Index(source[i+2:], "*/")
			if end < 0 {
				break
			}
			i += end + 4
			continue
		}
		if c == '<' && canStartRegexp {
			if expressions, consumed, ok := scanJSXEvidence(source[i:]); ok {
				tokens = append(tokens, evidenceToken{kind: 'x'})
				tokens = append(tokens, expressions...)
				tokens = append(tokens, evidenceToken{kind: 'x'})
				i += consumed
				canStartRegexp = false
				continue
			}
		}
		start := i
		token := evidenceToken{kind: 'p'}
		switch {
		case c == '`':
			i++
			tokens = append(tokens, evidenceToken{kind: 'x'})
			for i < len(source) {
				if source[i] == '\\' {
					i += 2
				} else if source[i] == '`' {
					i++
					break
				} else if source[i] == '$' && i+1 < len(source) && source[i+1] == '{' {
					expression, consumed, _ := scanModuleEvidence(source[i+2:], true)
					tokens = append(tokens, expression...)
					tokens = append(tokens, evidenceToken{kind: 'x'})
					i += consumed + 2
				} else {
					i++
				}
			}
			token.kind = 'x'
			canStartRegexp = false
		case c == '\'' || c == '"':
			i = skipEvidenceQuote(source, i)
			token.kind = 'x'
			if i > start+1 && source[i-1] == c {
				token.kind = 's'
				token.text = source[start+1 : i-1]
			}
			canStartRegexp = false
		case c == '/' && canStartRegexp:
			i++
			inClass := false
			for i < len(source) {
				c = source[i]
				i++
				if c == '\\' && i < len(source) {
					i++
				} else if c == '[' {
					inClass = true
				} else if c == ']' {
					inClass = false
				} else if c == '/' && !inClass || c == '\n' || c == '\r' {
					break
				}
			}
			for i < len(source) && identifierPart(source[i]) {
				i++
			}
			token.kind = 'x'
			canStartRegexp = false
		case identifierStart(c):
			i++
			for i < len(source) && identifierPart(source[i]) {
				i++
			}
			token.kind = 'i'
			token.text = source[start:i]
			switch token.text {
			case "return", "throw", "case", "default", "delete", "void", "typeof", "new", "in", "of", "yield", "await", "else", "do":
				canStartRegexp = true
			default:
				canStartRegexp = false
			}
		case c >= '0' && c <= '9':
			i++
			for i < len(source) && (identifierPart(source[i]) || source[i] == '.') {
				i++
			}
			token.kind = 'x'
			canStartRegexp = false
		default:
			i++
			if stopAtBrace {
				if c == '{' {
					braceDepth++
				} else if c == '}' {
					if braceDepth == 0 {
						return tokens, i, true
					}
					braceDepth--
				}
			}
			token.text = source[start:i]
			if token.text == "." && i+1 < len(source) && source[i] == '.' && source[i+1] == '.' {
				i += 2
				token.text = source[start:i]
			} else if i < len(source) && (token.text == "+" && source[i] == '+' || token.text == "-" && source[i] == '-' || token.text == "?" && source[i] == '.') {
				i++
				token.text = source[start:i]
			}
			switch token.text {
			case "(":
				control := false
				if len(tokens) > 0 {
					switch tokens[len(tokens)-1].text {
					case "if", "while", "for", "with", "switch", "catch":
						control = true
					}
				}
				controlParens = append(controlParens, control)
				canStartRegexp = true
			case ")":
				canStartRegexp = false
				if n := len(controlParens); n > 0 {
					canStartRegexp = controlParens[n-1]
					controlParens = controlParens[:n-1]
				}
			case "]", ".", "?.", "++", "--":
				canStartRegexp = false
			default:
				canStartRegexp = true
			}
		}
		tokens = append(tokens, token)
	}
	return tokens, len(source), false
}

// Recognize a complete JSX element or fragment before treating any text as
// opaque. In particular, an opening <T> alone may be TypeScript type syntax.
// Only expression-container tokens escape this recognizer; tag names, text,
// and quoted attributes cannot become module-loading evidence.
func scanJSXEvidence(source string) ([]evidenceToken, int, bool) {
	i := 1 // opening <
	name, end := scanJSXName(source, i)
	i = end
	if name == "" && (i >= len(source) || source[i] != '>') {
		return nil, 0, false
	}
	var tokens []evidenceToken
	expression := func() bool {
		part, consumed, closed := scanModuleEvidence(source[i+1:], true)
		if !closed {
			return false
		}
		tokens = append(tokens, evidenceToken{kind: 'x'})
		tokens = append(tokens, part...)
		tokens = append(tokens, evidenceToken{kind: 'x'})
		i += consumed + 1
		return true
	}
	if name != "" {
		for i < len(source) {
			for i < len(source) && strings.ContainsRune(" \t\r\n", rune(source[i])) {
				i++
			}
			if i >= len(source) {
				return nil, 0, false
			}
			if source[i] == '>' {
				break
			}
			if source[i] == '/' && i+1 < len(source) && source[i+1] == '>' {
				return tokens, i + 2, true
			}
			if source[i] == '{' {
				if !expression() {
					return nil, 0, false
				}
				continue
			}
			attribute, end := scanJSXName(source, i)
			if attribute == "" {
				return nil, 0, false
			}
			i = end
			for i < len(source) && strings.ContainsRune(" \t\r\n", rune(source[i])) {
				i++
			}
			if i >= len(source) || source[i] != '=' {
				// Keep the whitespace for the next boolean attribute.
				i = end
				continue
			}
			i++
			for i < len(source) && strings.ContainsRune(" \t\r\n", rune(source[i])) {
				i++
			}
			if i >= len(source) {
				return nil, 0, false
			}
			if source[i] == '{' {
				if !expression() {
					return nil, 0, false
				}
			} else if source[i] == '\'' || source[i] == '"' {
				// JSX attribute quotes are not JavaScript strings: backslashes
				// do not escape a closing quote.
				quote := source[i]
				i++
				for i < len(source) && source[i] != quote {
					i++
				}
				if i >= len(source) {
					return nil, 0, false
				}
				i++
			} else {
				return nil, 0, false
			}
		}
	}
	i++ // opening >
	for i < len(source) {
		switch source[i] {
		case '{':
			if !expression() {
				return nil, 0, false
			}
		case '<':
			if i+1 < len(source) && source[i+1] == '/' {
				closing, end := scanJSXName(source, i+2)
				if closing != name {
					return nil, 0, false
				}
				for end < len(source) && strings.ContainsRune(" \t\r\n", rune(source[end])) {
					end++
				}
				if end < len(source) && source[end] == '>' {
					return tokens, end + 1, true
				}
				return nil, 0, false
			}
			nested, consumed, ok := scanJSXEvidence(source[i:])
			if !ok {
				return nil, 0, false
			}
			tokens = append(tokens, nested...)
			i += consumed
		default:
			i++
		}
	}
	return nil, 0, false
}

func scanJSXName(source string, i int) (string, int) {
	start := i
	if i < len(source) && identifierStart(source[i]) {
		i++
		for i < len(source) && (identifierPart(source[i]) || strings.ContainsRune("-:.", rune(source[i]))) {
			i++
		}
	}
	return source[start:i], i
}

func skipEvidenceQuote(source string, i int) int {
	quote := source[i]
	for i++; i < len(source); i++ {
		if source[i] == '\\' {
			i++
		} else if source[i] == quote {
			return i + 1
		}
	}
	return len(source)
}
