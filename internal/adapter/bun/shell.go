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
			// A newline continuing a single-pipe command is not a fresh prefix.
			if c != '\n' || len(words) == 0 || words[len(words)-1] != "|" {
				finish()
			}
			if c == '&' || c == '|' {
				i++
			}
			i++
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
		if strings.HasPrefix(source[i:], "<<") {
			doc, end, ok := shellHeredocHeader(source, i+2)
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
		if quote == 0 && strings.ContainsRune(" \t\r\n;&|()<>", rune(c)) {
			break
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
		if quote != '\'' && (c == '`' || c == '$' && i+1 < len(source) && (source[i+1] == '(' || source[i+1] == '{')) {
			start, close := i+1, byte('`')
			if c == '$' {
				start++
				close = ')'
				if source[i+1] == '{' {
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
	for i < len(source) {
		c := source[i]
		if c == '\\' && quote != '\'' {
			if i+1 == len(source) {
				return i, false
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
		if quote != '\'' && (c == '`' || c == '$' && i+1 < len(source) && (source[i+1] == '(' || source[i+1] == '{') || close != '}' && quote == 0 && c == '(') {
			start, nestedClose := i+1, byte(')')
			if c == '`' {
				nestedClose = '`'
			} else if c == '$' {
				start++
				if source[i+1] == '{' {
					nestedClose = '}'
				}
			}
			var ok bool
			i, ok = shellOpaque(source, start, nestedClose)
			if !ok {
				return i, false
			}
			continue
		}
		// Parameter-default text is opaque expansion content, not a command
		// scope: its hashes, parentheses, and redirection text are literal.
		if close != '}' && quote == 0 && strings.HasPrefix(source[i:], "<<") {
			return i, false
		}
		if close != '}' && quote == 0 && c == '#' && (i == 0 || strings.ContainsRune(" \t\r\n;|&(", rune(source[i-1]))) {
			for i < len(source) && source[i] != '\n' {
				i++
			}
			continue
		}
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
	if i < len(source) && source[i] == '-' {
		doc.stripTabs = true
		i++
	}
	for i < len(source) && (source[i] == ' ' || source[i] == '\t') {
		i++
	}
	if i == len(source) || source[i] == '#' {
		return doc, i, false
	}
	hasDelimiter := false
	var delimiter strings.Builder
	var quote byte
	for i < len(source) {
		c := source[i]
		if quote == 0 && strings.ContainsRune(" \t\r\n;&|()<>", rune(c)) {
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
	return doc, i, hasDelimiter && quote == 0
}

func (doc shellHeredoc) skipBody(source string, i int) (int, bool) {
	for i < len(source) {
		matched := 0
		stripTabs := doc.stripTabs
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
