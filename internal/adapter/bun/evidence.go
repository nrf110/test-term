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
		if token.text != "export" && j+2 < len(tokens) && tokens[j].text == "(" && isModule(j+1) && tokens[j+2].text == ")" {
			return true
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
	tokens, _ := scanModuleEvidence(source, false)
	return tokens
}

// Template text is opaque, but ${...} interpolations contain executable code.
// Separate their tokens from surrounding text so syntax cannot bridge literals.
func scanModuleEvidence(source string, templateExpression bool) ([]evidenceToken, int) {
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
					expression, consumed := scanModuleEvidence(source[i+2:], true)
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
			if templateExpression {
				if c == '{' {
					braceDepth++
				} else if c == '}' {
					if braceDepth == 0 {
						return tokens, i
					}
					braceDepth--
				}
			}
			token.text = source[start:i]
			if i < len(source) && (token.text == "+" && source[i] == '+' || token.text == "-" && source[i] == '-' || token.text == "?" && source[i] == '.') {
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
	return tokens, len(source)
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
