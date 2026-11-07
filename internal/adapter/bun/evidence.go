package bun

import (
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type evidenceToken struct {
	kind    byte // identifier, string, legacy-escaped string, punctuation, or opaque literal
	text    string
	control bool
}

// importsBunTests works on lexical tokens, so comments can separate tokens but
// strings, templates, and regular expressions cannot supply executable syntax.
func importsBunTests(source, filename string) bool {
	// Bun's default JSX loaders apply to .js/.jsx and .tsx, but not
	// .mjs/.cjs or TypeScript's non-JSX extensions.
	ext := filepath.Ext(filename)
	jsx := ext == ".js" || ext == ".jsx" || ext == ".tsx"
	tokens, _, _ := scanModuleEvidence(source, jsx, false)
	// Legacy numeric escapes are valid in sloppy CommonJS strings, but not in
	// module specifiers or strict files. Keep that provenance on the token.
	legacyStrings := ext != ".mjs" && ext != ".mts"
	directives := true
	for i, token := range tokens {
		if directives {
			if token.kind == 's' || token.kind == 'l' {
				directiveEnd := i+1 == len(tokens) || tokens[i+1].text == ";" || tokens[i+1].kind == 'i' || tokens[i+1].kind == 's'
				if token.text == "use strict" && directiveEnd {
					legacyStrings = false
				}
				if i+1 < len(tokens) && tokens[i+1].text == ";" {
					continue
				}
			} else if token.text == ";" && i > 0 && (tokens[i-1].kind == 's' || tokens[i-1].kind == 'l') {
				continue
			}
			directives = false
		}
		if token.kind != 'i' || i+1 >= len(tokens) || i > 0 && (tokens[i-1].text == "." || tokens[i-1].text == "?.") {
			continue
		}
		next := tokens[i+1]
		if token.text == "import" && (next.kind == 's' || next.kind == 'l' || next.kind == 'i' || next.text == "{" || next.text == "*") {
			legacyStrings = false
		} else if token.text == "export" {
			switch next.text {
			case "{", "*", "default", "const", "let", "var", "function", "class", "async", "type":
				legacyStrings = false
			}
		}
	}
	for i, token := range tokens {
		if token.kind != 'i' || token.text != "import" && token.text != "export" && token.text != "require" {
			continue
		}
		if i > 0 && (tokens[i-1].text == "." || tokens[i-1].text == "?.") {
			continue
		}
		j := i + 1
		isModule := func(index int) bool {
			return index < len(tokens) && (tokens[index].kind == 's' || token.text == "require" && legacyStrings && tokens[index].kind == 'l') && tokens[index].text == "bun:test"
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
		if j+1 < len(tokens) && tokens[j].text == "type" && tokens[j+1].text != "from" && tokens[j+1].text != "," {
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
			if j+1 < len(tokens) && tokens[j].text == "as" && (tokens[j+1].kind == 'i' || token.text == "export" && tokens[j+1].kind == 's') {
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
			if len(closing) == 0 {
				return false
			}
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

func evidenceLineTerminator(source string) int {
	if source[0] == '\n' || source[0] == '\r' {
		return 1
	}
	if strings.HasPrefix(source, "\u2028") || strings.HasPrefix(source, "\u2029") {
		return 3
	}
	return 0
}

type evidenceParen struct {
	control      bool
	functionBody bool
	declaration  bool
}

// Objects and function/class expressions end an expression; statement blocks
// and declarations instead permit a following regular-expression literal.
type evidenceBrace struct {
	statement   bool
	regexpAfter bool
	parenDepth  int
}

type evidenceClass struct {
	braceDepth  int
	parenDepth  int
	declaration bool
}

type evidenceConditional struct {
	braceDepth   int
	parenDepth   int
	bracketDepth int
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
	var parens []evidenceParen
	var braces []evidenceBrace
	var classes []evidenceClass
	var conditionals []evidenceConditional
	bracketDepth := 0
	canStartRegexp := true
	statementExpected := !stopAtBrace
	var pendingFunction, functionDeclaration, functionBody, bodyDeclaration bool
	for i := 0; i < len(source); {
		c := source[i]
		if n := evidenceWhitespace(source[i:]); n > 0 {
			i += n
			continue
		}
		if c == '/' && i+1 < len(source) && source[i+1] == '/' {
			i += 2
			for i < len(source) && evidenceLineTerminator(source[i:]) == 0 {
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
				statementExpected = false
				continue
			}
		}
		start := i
		token := evidenceToken{kind: 'p'}
		switch {
		case c == '`':
			tokens, i, _ = scanEvidenceTemplate(source, i, jsx, tokens)
			token.kind = 'x'
			canStartRegexp = false
			statementExpected = false
		case c == '\'' || c == '"':
			i = skipEvidenceQuote(source, i)
			token.kind = 'x'
			if i > start+1 && source[i-1] == c {
				if value, kind := evidenceStringValue(source[start+1 : i-1]); kind != 0 {
					token.kind = kind
					token.text = value
				}
			}
			canStartRegexp = false
			statementExpected = false
		case c == '/' && canStartRegexp:
			i++
			inClass := false
			closed := false
			for i < len(source) && evidenceLineTerminator(source[i:]) == 0 {
				c = source[i]
				i++
				if c == '\\' && i < len(source) && evidenceLineTerminator(source[i:]) == 0 {
					i++
				} else if c == '[' {
					inClass = true
				} else if c == ']' {
					inClass = false
				} else if c == '/' && !inClass {
					closed = true
					break
				}
			}
			for closed && i < len(source) && evidenceWhitespace(source[i:]) == 0 && identifierPart(source[i]) {
				i++
			}
			token.kind = 'x'
			canStartRegexp = false
			statementExpected = false
		case identifierStart(c):
			i++
			for i < len(source) && evidenceWhitespace(source[i:]) == 0 && identifierPart(source[i]) {
				i++
			}
			token.kind = 'i'
			token.text = source[start:i]
			member := len(tokens) > 0 && (tokens[len(tokens)-1].text == "." || tokens[len(tokens)-1].text == "?.")
			if member {
				canStartRegexp = false
				statementExpected = false
				break
			}
			switch token.text {
			case "if", "while", "for", "with", "switch", "catch":
				token.control = statementExpected
			}
			if token.text == "function" {
				pendingFunction = true
				functionDeclaration = statementExpected
			}
			if token.text == "class" {
				classes = append(classes, evidenceClass{braceDepth: len(braces), parenDepth: len(parens), declaration: statementExpected})
			}
			switch token.text {
			case "return", "throw", "case", "default", "delete", "void", "typeof", "new", "in", "of", "yield", "await", "else", "do":
				canStartRegexp = true
			default:
				canStartRegexp = false
			}
			switch token.text {
			case "else", "do", "try", "finally", "catch":
				statementExpected = true
			case "export", "default", "async":
				// These may prefix a function declaration at statement level.
			default:
				statementExpected = false
			}
		case c >= '0' && c <= '9':
			i++
			for i < len(source) && evidenceWhitespace(source[i:]) == 0 && (identifierPart(source[i]) || source[i] == '.') {
				i++
			}
			token.kind = 'x'
			canStartRegexp = false
			statementExpected = false
		default:
			i++
			if stopAtBrace && c == '}' && len(braces) == 0 {
				return tokens, i, true
			}
			token.text = source[start:i]
			if token.text == "." && i+1 < len(source) && source[i] == '.' && source[i+1] == '.' {
				i += 2
				token.text = source[start:i]
			} else if i < len(source) && (token.text == "+" && source[i] == '+' || token.text == "-" && source[i] == '-' || token.text == "?" && (source[i] == '.' || source[i] == '?') || token.text == "=" && source[i] == '>') {
				i++
				token.text = source[start:i]
			}
			if n := len(classes); n > 0 && classes[n-1].braceDepth == len(braces) && classes[n-1].parenDepth == len(parens) {
				if token.text == ":" || token.text == "=" || token.text == "(" && len(tokens) > 0 && tokens[len(tokens)-1].text == "class" {
					classes = classes[:n-1] // property named class, not a class body
				}
			}
			switch token.text {
			case "(":
				paren := evidenceParen{functionBody: pendingFunction, declaration: functionDeclaration}
				pendingFunction = false
				if len(tokens) > 0 {
					paren.control = tokens[len(tokens)-1].control
				}
				parens = append(parens, paren)
				canStartRegexp = true
				statementExpected = false
			case ")":
				canStartRegexp = false
				statementExpected = false
				if n := len(parens); n > 0 {
					paren := parens[n-1]
					parens = parens[:n-1]
					canStartRegexp = paren.control
					statementExpected = paren.control
					functionBody, bodyDeclaration = paren.functionBody, paren.declaration
				}
			case "{":
				brace := evidenceBrace{statement: statementExpected, regexpAfter: statementExpected}
				if functionBody {
					brace = evidenceBrace{statement: true, regexpAfter: bodyDeclaration}
				} else if !statementExpected && len(tokens) > 0 && (tokens[len(tokens)-1].text == "=>" || tokens[len(tokens)-1].text == ")") {
					// Arrow functions and object methods contain statements, but
					// closing their bodies does not end a statement declaration.
					brace = evidenceBrace{statement: true}
				}
				if n := len(classes); n > 0 && !functionBody && classes[n-1].braceDepth == len(braces) && classes[n-1].parenDepth == len(parens) {
					brace = evidenceBrace{statement: true, regexpAfter: classes[n-1].declaration}
					classes = classes[:n-1]
				}
				functionBody = false
				brace.parenDepth = len(parens)
				braces = append(braces, brace)
				canStartRegexp = true
				statementExpected = brace.statement
			case "}":
				canStartRegexp = true
				if n := len(braces); n > 0 {
					canStartRegexp = braces[n-1].regexpAfter
					braces = braces[:n-1]
				}
				statementExpected = canStartRegexp
			case ";":
				canStartRegexp = true
				statementExpected = len(parens) == 0 || len(braces) > 0 && braces[len(braces)-1].statement && len(parens) == braces[len(braces)-1].parenDepth
			case "[":
				bracketDepth++
				canStartRegexp = true
				statementExpected = false
			case "?":
				conditionals = append(conditionals, evidenceConditional{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth})
				canStartRegexp = true
				statementExpected = false
			case ":":
				canStartRegexp = true
				conditional := len(conditionals) > 0 && conditionals[len(conditionals)-1] == (evidenceConditional{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth})
				if conditional {
					conditionals = conditionals[:len(conditionals)-1]
				}
				statementExpected = !conditional && (len(braces) == 0 || braces[len(braces)-1].statement)
			case "]":
				if bracketDepth > 0 {
					bracketDepth--
				}
				canStartRegexp = false
				statementExpected = false
			case ".", "?.", "++", "--":
				canStartRegexp = false
				statementExpected = false
			default:
				canStartRegexp = true
				statementExpected = false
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
			i = skipJSXTrivia(source, i)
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
			i = skipJSXTrivia(source, i)
			if i >= len(source) || source[i] != '=' {
				// Keep the whitespace for the next boolean attribute.
				i = end
				continue
			}
			i++
			i = skipJSXTrivia(source, i)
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
				end = skipJSXTrivia(source, end)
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

// Comments are trivia in tags, not in JSX child text. In particular a tag
// comment must not make the recognizer expose literal children as JavaScript.
func skipJSXTrivia(source string, i int) int {
	for i < len(source) {
		if n := evidenceWhitespace(source[i:]); n > 0 {
			i += n
		} else if strings.HasPrefix(source[i:], "/*") {
			end := strings.Index(source[i+2:], "*/")
			if end < 0 {
				return len(source)
			}
			i += end + 4
		} else if strings.HasPrefix(source[i:], "//") {
			i += 2
			for i < len(source) && evidenceLineTerminator(source[i:]) == 0 {
				i++
			}
		} else {
			break
		}
	}
	return i
}

// JSX component type arguments are TypeScript, not JSX children. Balance
// nested generics while keeping quoted types and comments opaque.
func scanJSXTypeArguments(source string, i int) (int, bool) {
	depth := 0
	for i < len(source) {
		switch source[i] {
		case '`':
			_, end, closed := scanEvidenceTemplate(source, i, false, nil)
			if !closed {
				return 0, false
			}
			i = end
			continue
		case '\'', '"':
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
				for i < len(source) && evidenceLineTerminator(source[i:]) == 0 {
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
	if i < len(source) && evidenceWhitespace(source[i:]) == 0 && identifierStart(source[i]) {
		i++
		for i < len(source) && evidenceWhitespace(source[i:]) == 0 && (identifierPart(source[i]) || strings.ContainsRune("-:.", rune(source[i]))) {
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

// Share template balancing with executable source even when the caller, such
// as JSX type arguments, discards every interpolation token as opaque type text.
func scanEvidenceTemplate(source string, i int, jsx bool, tokens []evidenceToken) ([]evidenceToken, int, bool) {
	tokens = append(tokens, evidenceToken{kind: 'x'})
	for i++; i < len(source); {
		switch source[i] {
		case '\\':
			i++
			if i < len(source) {
				i++
			}
		case '`':
			return tokens, i + 1, true
		case '$':
			if i+1 < len(source) && source[i+1] == '{' {
				expression, consumed, closed := scanModuleEvidence(source[i+2:], jsx, true)
				// Keep interpolation punctuation nested for import() options,
				// while retaining executable references within the expression.
				tokens = append(tokens, evidenceToken{kind: 'p', text: "{"})
				tokens = append(tokens, expression...)
				tokens = append(tokens, evidenceToken{kind: 'p', text: "}"}, evidenceToken{kind: 'x'})
				i += consumed + 2
				if !closed {
					return tokens, i, false
				}
			} else {
				i++
			}
		default:
			i++
		}
	}
	return tokens, i, false
}

// Unescaped strings retain a slice of the source. Decode escapes only when
// needed, using JavaScript (not Go) string rules for module specifiers.
func evidenceStringValue(source string) (string, byte) {
	first := strings.IndexAny(source, "\\\r\n")
	if first < 0 {
		return source, 's'
	}
	if source[first] != '\\' {
		return "", 0
	}
	var value strings.Builder
	value.Grow(len(source))
	value.WriteString(source[:first])
	kind := byte('s')
	for i := first; i < len(source); i++ {
		c := source[i]
		if c == '\r' || c == '\n' {
			return "", 0
		}
		if c != '\\' {
			value.WriteByte(c)
			continue
		}
		i++
		if i >= len(source) {
			return "", 0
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
		case '0', '1', '2', '3', '4', '5', '6', '7':
			if c != '0' || i+1 < len(source) && source[i+1] >= '0' && source[i+1] <= '9' {
				kind = 'l'
			}
			decoded := rune(c - '0')
			limit := 2
			if c <= '3' {
				limit = 3
			}
			for digits := 1; digits < limit && i+1 < len(source) && source[i+1] >= '0' && source[i+1] <= '7'; digits++ {
				i++
				decoded = decoded*8 + rune(source[i]-'0')
			}
			value.WriteRune(decoded)
		case '8', '9':
			kind = 'l'
			value.WriteByte(c)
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
					return "", 0
				}
			}
			if end > len(source) || end == start {
				return "", 0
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
					return "", 0
				}
				decoded = decoded*16 + rune(digit)
				if decoded > utf8.MaxRune {
					return "", 0
				}
			}
			value.WriteRune(decoded)
			i = end - 1
			if braced {
				i++
			}
		default:
			if n := evidenceLineTerminator(source[i:]); n > 0 {
				i += n - 1 // UTF-8 line continuation
				continue
			}
			value.WriteByte(c) // quote, backslash, or a JS identity escape
		}
	}
	return value.String(), kind
}
