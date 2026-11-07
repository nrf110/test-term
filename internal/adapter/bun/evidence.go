package bun

import (
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type evidenceToken struct {
	kind byte // identifier, string, punctuation, or opaque literal
	text string
}

// importsBunTests works on lexical tokens, so comments can separate tokens but
// strings, templates, and regular expressions cannot supply executable syntax.
func importsBunTests(source, filename string) bool {
	// Bun's default JSX loaders apply to .js/.jsx and .tsx, but not
	// .mjs/.cjs or TypeScript's non-JSX extensions.
	ext := filepath.Ext(filename)
	jsx := ext == ".js" || ext == ".jsx" || ext == ".tsx"
	tokens, _, _ := scanModuleEvidence(source, jsx, false)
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
		if token.text != "export" && j+2 < len(tokens) && tokens[j].kind == 'p' && tokens[j].text == "(" && isModule(j+1) {
			if moduleCallEnds(tokens, j+2, token.text == "import") {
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

// import() accepts an optional options expression; require() accepts only the
// literal module argument. Both permit a trailing comma.
func moduleCallEnds(tokens []evidenceToken, i int, options bool) bool {
	if tokens[i].kind != 'p' {
		return false
	}
	if tokens[i].text == ")" {
		return true
	}
	if tokens[i].text != "," {
		return false
	}
	i++
	if i < len(tokens) && tokens[i].kind == 'p' && tokens[i].text == ")" {
		return true
	}
	if !options || i >= len(tokens) || tokens[i].text == "..." {
		return false
	}
	var stack [8]byte
	closing := stack[:0]
	start := i
	for ; i < len(tokens); i++ {
		if tokens[i].kind != 'p' {
			continue
		}
		text := tokens[i].text
		switch text {
		case "(", "[", "{":
			close := byte(')')
			if text == "[" {
				close = ']'
			} else if text == "{" {
				close = '}'
			}
			closing = append(closing, close)
		case ")", "]", "}":
			if len(closing) == 0 {
				return text == ")" && i > start
			}
			if closing[len(closing)-1] != text[0] {
				return false
			}
			closing = closing[:len(closing)-1]
		case ",":
			if len(closing) == 0 {
				return i > start && i+1 < len(tokens) && tokens[i+1].kind == 'p' && tokens[i+1].text == ")"
			}
		case ";":
			return false
		}
	}
	return false
}

// Return a byte width, rather than trimming the source, so expression-container
// offsets remain relative to their original source, including a UTF-8 BOM.
func evidenceWhitespace(source string) int {
	switch source[0] {
	case ' ', '\t', '\r', '\n', '\v', '\f':
		return 1
	}
	if source[0] < utf8.RuneSelf {
		return 0
	}
	r, width := utf8.DecodeRuneInString(source)
	switch r {
	case '\u00a0', '\u1680', '\u2000', '\u2001', '\u2002', '\u2003',
		'\u2004', '\u2005', '\u2006', '\u2007', '\u2008', '\u2009',
		'\u200a', '\u2028', '\u2029', '\u202f', '\u205f', '\u3000', '\ufeff':
		return width
	}
	return 0
}

func identifierStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$' || c >= 128
}

func identifierPart(c byte) bool {
	return identifierStart(c) || c >= '0' && c <= '9'
}

// Template and JSX text are opaque, but their expression containers contain
// executable code. Separate their tokens so syntax cannot bridge literals.
func scanModuleEvidence(source string, jsx, stopAtBrace bool) ([]evidenceToken, int, bool) {
	var tokens []evidenceToken
	var controlParens []bool
	canStartRegexp := true
	braceDepth := 0
	for i := 0; i < len(source); {
		c := source[i]
		if n := evidenceWhitespace(source[i:]); n > 0 {
			i += n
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
		if jsx && c == '<' && canStartRegexp {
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
					expression, consumed, _ := scanModuleEvidence(source[i+2:], jsx, true)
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
				if value, valid := evidenceStringValue(source[start+1 : i-1]); valid {
					token.kind = 's'
					token.text = value
				}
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
			for i < len(source) && evidenceWhitespace(source[i:]) == 0 && identifierPart(source[i]) {
				i++
			}
			token.kind = 'x'
			canStartRegexp = false
		case identifierStart(c):
			i++
			for i < len(source) && evidenceWhitespace(source[i:]) == 0 && identifierPart(source[i]) {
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
			for i < len(source) && evidenceWhitespace(source[i:]) == 0 && (identifierPart(source[i]) || source[i] == '.') {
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
	if i < len(source) && source[i] == '<' {
		var ok bool
		i, ok = scanJSXTypeArguments(source, i)
		if !ok {
			return nil, 0, false
		}
	}
	if name == "" && (i >= len(source) || source[i] != '>') {
		return nil, 0, false
	}
	var tokens []evidenceToken
	expression := func() bool {
		part, consumed, closed := scanModuleEvidence(source[i+1:], true, true)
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

// JSX component type arguments are TypeScript, not JSX children. Balance
// nested generics while keeping quoted types and comments opaque.
func scanJSXTypeArguments(source string, i int) (int, bool) {
	depth := 0
	for i < len(source) {
		switch source[i] {
		case '\'', '"', '`':
			end := skipEvidenceQuote(source, i)
			if end <= i+1 || source[end-1] != source[i] {
				return 0, false
			}
			i = end
			continue
		case '/':
			if i+1 < len(source) && source[i+1] == '*' {
				end := strings.Index(source[i+2:], "*/")
				if end < 0 {
					return 0, false
				}
				i += end + 4
				continue
			}
			if i+1 < len(source) && source[i+1] == '/' {
				for i < len(source) && source[i] != '\n' && source[i] != '\r' {
					i++
				}
				continue
			}
		case '<':
			depth++
		case '>':
			if i > 0 && source[i-1] == '=' {
				break // function type =>
			}
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
		i++
	}
	return 0, false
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

// Unescaped strings retain a slice of the source. Decode escapes only when
// needed, using JavaScript (not Go) string rules for module specifiers.
func evidenceStringValue(source string) (string, bool) {
	first := strings.IndexAny(source, "\\\r\n")
	if first < 0 {
		return source, true
	}
	if source[first] != '\\' {
		return "", false
	}
	var value strings.Builder
	value.Grow(len(source))
	value.WriteString(source[:first])
	for i := first; i < len(source); i++ {
		c := source[i]
		if c == '\r' || c == '\n' {
			return "", false
		}
		if c != '\\' {
			value.WriteByte(c)
			continue
		}
		i++
		if i >= len(source) {
			return "", false
		}
		switch c = source[i]; c {
		case '\n':
			continue
		case '\r':
			if i+1 < len(source) && source[i+1] == '\n' {
				i++
			}
			continue
		case 'b':
			value.WriteByte('\b')
		case 'f':
			value.WriteByte('\f')
		case 'n':
			value.WriteByte('\n')
		case 'r':
			value.WriteByte('\r')
		case 't':
			value.WriteByte('\t')
		case 'v':
			value.WriteByte('\v')
		case '0':
			if i+1 < len(source) && source[i+1] >= '0' && source[i+1] <= '9' {
				return "", false
			}
			value.WriteByte(0)
		case '1', '2', '3', '4', '5', '6', '7', '8', '9':
			return "", false // legacy numeric escapes are not module syntax
		case 'x', 'u':
			digits := 2
			if c == 'u' {
				digits = 4
			}
			start := i + 1
			end := start + digits
			braced := c == 'u' && start < len(source) && source[start] == '{'
			if braced {
				start++
				end = start
				for end < len(source) && source[end] != '}' {
					end++
				}
				if end >= len(source) {
					return "", false
				}
			}
			if end > len(source) || end == start {
				return "", false
			}
			var decoded rune
			for j := start; j < end; j++ {
				var digit byte
				switch h := source[j]; {
				case h >= '0' && h <= '9':
					digit = h - '0'
				case h >= 'a' && h <= 'f':
					digit = h - 'a' + 10
				case h >= 'A' && h <= 'F':
					digit = h - 'A' + 10
				default:
					return "", false
				}
				decoded = decoded*16 + rune(digit)
				if decoded > utf8.MaxRune {
					return "", false
				}
			}
			value.WriteRune(decoded)
			i = end - 1
			if braced {
				i++
			}
		default:
			if strings.HasPrefix(source[i:], "\u2028") || strings.HasPrefix(source[i:], "\u2029") {
				i += 2 // UTF-8 line continuation
				continue
			}
			value.WriteByte(c) // quote, backslash, or a JS identity escape
		}
	}
	return value.String(), true
}
