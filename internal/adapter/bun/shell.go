package bun

import "strings"

// runsBunTests recognizes literal command prefixes, not shell evaluation. Quoted
// words and substitutions remain opaque; heredoc input is never command text.
func runsBunTests(source string) bool {
	var words []string
	var heredocs []shellHeredoc
	found := false
	finish := func() {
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
		found = found || i+1 < len(words) && words[i] == "bun" && words[i+1] == "test"
		words = words[:0]
	}
	for i := 0; i < len(source); {
		c := source[i]
		if c == '\\' && i+1 < len(source) && source[i+1] == '\n' {
			i += 2
			continue
		}
		if c == ' ' || c == '\t' {
			i++
			continue
		}
		if c == '#' {
			for i < len(source) && source[i] != '\n' {
				i++
			}
			continue
		}
		next := shellContinuationEnd(source, i+1)
		logicalOperator := (c == '&' || c == '|') && next < len(source) && source[next] == c
		if c == ';' || c == '\n' || logicalOperator {
			// A newline continuing a single-pipe command is not a fresh prefix.
			if c != '\n' || len(words) == 0 || words[len(words)-1] != "|" {
				finish()
			}
			if logicalOperator {
				i = next + 1
			} else {
				i++
			}
			if c == '\n' {
				for _, doc := range heredocs {
					var ok bool
					i, ok = doc.skipBody(source, i)
					if !ok {
						return false
					}
				}
				heredocs = heredocs[:0]
			}
			continue
		}
		if c == '<' && next < len(source) && source[next] == '<' {
			doc, end, ok := shellHeredocHeader(source, next+1)
			if !ok {
				return false
			}
			heredocs = append(heredocs, doc)
			words = append(words, "<<")
			i = end
			continue
		}
		if c == '(' {
			end, ok := shellOpaque(source, i+1, ')')
			if !ok {
				return false
			}
			words = append(words, source[i:end])
			i = end
			continue
		}
		// Single pipes, redirects, and grouping do not introduce command prefixes.
		if strings.ContainsRune("|&)", rune(c)) || c == '<' || c == '>' {
			words = append(words, source[i:i+1])
			i++
			continue
		}
		word, end, ok := shellWord(source, i)
		if !ok {
			return false
		}
		words = append(words, word)
		i = end
	}
	if len(heredocs) != 0 {
		return false
	}
	finish()
	return found
}

// shellContinuationEnd skips only unquoted physical continuations. Callers
// apply it at token boundaries, never to quoted words or heredoc bodies.
func shellContinuationEnd(source string, i int) int {
	for i+1 < len(source) && source[i] == '\\' && source[i+1] == '\n' {
		i += 2
	}
	return i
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

func shellWord(source string, i int) (string, int, bool) {
	var word strings.Builder
	var quote byte
	for i < len(source) {
		c := source[i]
		if quote == 0 && strings.ContainsRune(" \t\n;&|()<>", rune(c)) {
			break
		}
		next := i + 1
		if c == '$' {
			next = shellContinuationEnd(source, next)
		}
		if quote == 0 && c == '$' {
			if next < len(source) && source[next] == '\'' {
				end, ok := shellANSIQuote(source, next+1, nil)
				if !ok {
					return "", end, false
				}
				// Keep the quoted spelling opaque, even if it decodes to bun.
				word.WriteString(source[i:end])
				i = end
				continue
			}
		}
		if c == '\\' && quote != '\'' {
			if i+1 == len(source) {
				return "", i, false
			}
			if source[i+1] != '\n' {
				word.WriteString(source[i : i+2])
			}
			i += 2
			continue
		}
		if quote != '\'' && (c == '`' || c == '$' && next < len(source) && (source[next] == '(' || source[next] == '{')) {
			start, close := i+1, byte('`')
			if c == '$' {
				start = next + 1
				close = ')'
				if source[next] == '{' {
					close = '}'
				}
			}
			end, ok := shellOpaque(source, start, close)
			if !ok {
				return "", i, false
			}
			word.WriteString(source[i:end])
			i = end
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
	return word.String(), i, quote == 0
}

// shellOpaque keeps each substitution's quote scope separate from its caller.
// It only balances delimiters; shell grammar needing more than that (notably a
// heredoc inside a substitution) is rejected rather than exposing its contents.
func shellOpaque(source string, i int, close byte) (int, bool) {
	var quote byte
	// Continuations do not create word boundaries; escaped characters and
	// quoted or expanded words do not turn a following hash into a comment.
	wordBoundary := true
	for i < len(source) {
		c := source[i]
		next := shellContinuationEnd(source, i+1)
		if quote == 0 && c == '$' {
			if next < len(source) && source[next] == '\'' {
				end, ok := shellANSIQuote(source, next+1, nil)
				if !ok {
					return end, false
				}
				wordBoundary = false
				i = end
				continue
			}
		}
		if c == '\\' && quote != '\'' {
			if i+1 == len(source) {
				return i, false
			}
			if source[i+1] != '\n' {
				wordBoundary = false
			}
			i += 2
			continue
		}
		if close == '`' {
			if c == '`' {
				return i + 1, true
			}
			i++
			continue
		}
		if quote == 0 && c == close {
			return i + 1, true
		}
		if quote != '\'' && (c == '`' || c == '$' && next < len(source) && (source[next] == '(' || source[next] == '{') || close != '}' && quote == 0 && c == '(') {
			start, nestedClose := i+1, byte(')')
			if c == '`' {
				nestedClose = '`'
			} else if c == '$' {
				start = next + 1
				if source[next] == '{' {
					nestedClose = '}'
				}
			}
			var ok bool
			i, ok = shellOpaque(source, start, nestedClose)
			if !ok {
				return i, false
			}
			wordBoundary = c == '('
			continue
		}
		// Parameter-default text is opaque expansion content, not a command
		// scope: its hashes, parentheses, and redirection text are literal.
		if close != '}' && quote == 0 && c == '<' && next < len(source) && source[next] == '<' {
			return i, false
		}
		if close != '}' && quote == 0 && c == '#' && wordBoundary {
			for i < len(source) && source[i] != '\n' {
				i++
			}
			continue
		}
		wordBoundary = quote == 0 && strings.ContainsRune(" \t\n;|&()<>", rune(c))
		if c == '\'' || c == '"' {
			if quote == 0 {
				quote = c
			} else if quote == c {
				quote = 0
			}
		}
		i++
	}
	return i, false
}

type shellHeredoc struct {
	delimiter string
	stripTabs bool
	quoted    bool
}

func shellHeredocHeader(source string, i int) (shellHeredoc, int, bool) {
	var doc shellHeredoc
	i = shellContinuationEnd(source, i)
	if i < len(source) && source[i] == '-' {
		doc.stripTabs = true
		i++
	}
	hasDelimiter := false
	var delimiter strings.Builder
	var quote byte
	for i < len(source) {
		c := source[i]
		if !hasDelimiter && quote == 0 {
			if c == ' ' || c == '\t' {
				i++
				continue
			}
			if c == '#' {
				return doc, i, false
			}
		}
		if quote == 0 && c == '$' {
			start := shellContinuationEnd(source, i+1)
			if start < len(source) && source[start] == '"' {
				// Locale translation can change the delimiter. Do not guess
				// where its body ends from the untranslated source spelling.
				return doc, start, false
			}
			if start < len(source) && (source[start] == '(' || source[start] == '{') {
				close := byte(')')
				if source[start] == '{' {
					close = '}'
				}
				end, ok := shellOpaque(source, start+1, close)
				if !ok || strings.ContainsAny(source[start:end], "'\"`\\") {
					return doc, end, false
				}
				// Heredoc delimiters do not perform command or parameter expansion.
				// Keep this entire token, including spaces and nested delimiters.
				// More complex quoting is rejected rather than guessed.
				delimiter.WriteByte('$')
				delimiter.WriteString(source[start:end])
				hasDelimiter = true
				i = end
				continue
			}
			if start < len(source) && source[start] == '\'' {
				end, ok := shellANSIQuote(source, start+1, &delimiter)
				if !ok {
					return doc, end, false
				}
				hasDelimiter = true
				doc.quoted = true
				i = end
				continue
			}
		}
		if quote == 0 && c == '`' {
			end, ok := shellOpaque(source, i+1, '`')
			if !ok || strings.ContainsAny(source[i+1:end-1], "'\"\\") {
				return doc, end, false
			}
			// Backtick-shaped delimiters are literal too. Consume their
			// punctuation as one token so it cannot become command text.
			delimiter.WriteString(source[i:end])
			hasDelimiter = true
			i = end
			continue
		}
		if quote == 0 && strings.ContainsRune(" \t\n;&|()<>", rune(c)) {
			break
		}
		if c == '\\' && quote != '\'' {
			if i+1 == len(source) {
				return doc, i, false
			}
			next := source[i+1]
			if quote != '"' || strings.ContainsRune("$`\"\\\n", rune(next)) {
				doc.quoted = doc.quoted || next != '\n'
				i++
				if next == '\n' {
					i++
					continue
				}
			}
		} else if c == '\'' || c == '"' {
			if quote == 0 {
				hasDelimiter = true
				doc.quoted = true
				quote = c
				i++
				continue
			} else if quote == c {
				quote = 0
				i++
				continue
			}
		}
		hasDelimiter = true
		delimiter.WriteByte(source[i])
		i++
	}
	doc.delimiter = delimiter.String()
	// Quote removal can encode Bash's internal quote markers even in ordinary
	// quoted or escaped segments. Reject them regardless of their spelling.
	if strings.ContainsAny(doc.delimiter, "\x01\x7f") {
		return doc, i, false
	}
	return doc, i, hasDelimiter && quote == 0
}

// shellANSIQuote locates Bash $'...' quoting without interpreting shell syntax.
// A non-nil delimiter also decodes shared Bash escapes for heredoc matching;
// ordinary words retain their opaque spelling and need only the closing quote.
func shellANSIQuote(source string, start int, delimiter *strings.Builder) (int, bool) {
	end := start
	for end < len(source) && source[end] != '\'' {
		if source[end] == '\\' {
			end++
		}
		end++
	}
	if end >= len(source) {
		return len(source), false
	}
	if delimiter == nil {
		return end + 1, true
	}
	for i := start; i < end; {
		c := source[i]
		i++
		if c == '\\' && i < end {
			c = source[i]
			i++
			switch c {
			case 'a':
				c = '\a'
			case 'b':
				c = '\b'
			case 'e', 'E':
				c = 0x1b
			case 'f':
				c = '\f'
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'v':
				c = '\v'
			case 'u', 'U':
				// Unicode escapes differ between the baseline and newer Bash.
				// Reject the header instead of guessing where its body ends.
				return end + 1, false
			case '\\', '\'', '"', '?':
			case '0', '1', '2', '3', '4', '5', '6', '7':
				c -= '0'
				for n := 1; n < 3 && i < end && source[i] >= '0' && source[i] <= '7'; n++ {
					c = c*8 + source[i] - '0'
					i++
				}
			case 'x':
				braced := i < end && source[i] == '{'
				if braced {
					i++
				}
				digits := 0
				value := byte(0)
				for i < end && (braced || digits < 2) {
					digit, ok := shellHexDigit(source[i])
					if !ok {
						break
					}
					value = value*16 + digit
					i++
					digits++
				}
				if braced && i < end && source[i] == '}' {
					i++
				}
				if digits == 0 && !braced {
					delimiter.WriteByte('\\')
				} else {
					c = value
				}
			case 'c':
				if i < end {
					if source[i] == '?' || source[i] == '\\' {
						// Control-? and control-backslash differ across Bash versions.
						return end + 1, false
					}
					c = source[i] & 0x1f
					i++
				} else {
					c = '\\'
				}
			default:
				delimiter.WriteByte('\\')
			}
		}
		// Shell strings cannot contain NUL. The rest of this quoted segment
		// vanishes, while subsequent concatenated delimiter parts remain.
		if c == 0 {
			return end + 1, true
		}
		// Bash's internal quote markers alter these delimiter bytes on the
		// baseline. Reject them rather than match a premature body terminator.
		if c == 0x01 || c == 0x7f {
			return end + 1, false
		}
		delimiter.WriteByte(c)
	}
	return end + 1, true
}

func shellHexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func (doc shellHeredoc) skipBody(source string, i int) (int, bool) {
	// Bash matches the literal line before stripping <<- tabs. A delimiter
	// starting with a tab can only match that literal line: stripping all
	// leading tabs can never produce it.
	stripLeadingTabs := doc.stripTabs && !strings.HasPrefix(doc.delimiter, "\t")
	for i < len(source) {
		matched := 0
		stripTabs := stripLeadingTabs
		for {
			end := strings.IndexByte(source[i:], '\n')
			next := len(source)
			continued := false
			if end < 0 {
				end = len(source)
			} else {
				end += i
				next = end + 1
				if !doc.quoted {
					backslashes := 0
					for j := end; j > i && source[j-1] == '\\'; j-- {
						backslashes++
					}
					continued = backslashes%2 != 0
				}
			}
			line := source[i:end]
			if continued {
				line = line[:len(line)-1]
			}
			// Continuations join physical lines before delimiter matching and
			// <<- tab stripping; only the logical line's leading tabs vanish.
			if stripTabs {
				line = strings.TrimLeft(line, "\t")
				stripTabs = len(line) == 0
			}
			if matched >= 0 {
				if strings.HasPrefix(doc.delimiter[matched:], line) {
					matched += len(line)
				} else {
					matched = -1
				}
			}
			i = next
			if !continued {
				break
			}
		}
		if matched == len(doc.delimiter) {
			return i, true
		}
	}
	return i, false
}
