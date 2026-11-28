package bun

import "strings"

// runsBunTests recognizes literal command prefixes, not shell evaluation. Quoted
// words and substitutions remain opaque; heredoc input is never command text.
func runsBunTests(source string) bool {
	scan := shellScanner{}
	var words []string
	var heredocs []shellHeredoc
	var cases []shellCasePhase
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
		if len(cases) > 0 && cases[len(cases)-1] == shellCasePattern {
			end, closed, ok := scan.shellCasePatternEnd(source, i)
			if !ok {
				return false
			}
			if closed {
				cases = cases[:len(cases)-1]
				words = append(words, "esac")
			} else {
				cases[len(cases)-1] = shellCaseBody
				// A pattern closes a structural function-keyword boundary,
				// not a supported literal Bun command prefix.
				words = append(words, ")")
			}
			i = end
			continue
		}
		next := shellContinuationEnd(source, i+1)
		logicalOperator := (c == '&' || c == '|') && next < len(source) && source[next] == c
		if c == ';' && len(cases) > 0 && cases[len(cases)-1] == shellCaseBody &&
			next < len(source) && strings.ContainsRune(";&|", rune(source[next])) {
			// Bash uses ;;, ;&, and ;;&; zsh also accepts ;|. None of
			// their following patterns may be interpreted as commands.
			finish()
			i = shellContinuationEnd(source, next+1)
			if source[next] == ';' && i < len(source) && source[i] == '&' {
				i++
			}
			cases[len(cases)-1] = shellCasePattern
			continue
		}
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
		redirectStart := i
		for redirectStart < len(source) && source[redirectStart] >= '0' && source[redirectStart] <= '9' {
			redirectStart = shellContinuationEnd(source, redirectStart+1)
		}
		second := next
		if redirectStart != i {
			second = shellContinuationEnd(source, redirectStart+1)
		}
		if redirectStart < len(source) && source[redirectStart] == '<' && second < len(source) && source[second] == '<' {
			doc, end, ok := scan.shellHeredocHeader(source, second+1)
			if !ok {
				return false
			}
			heredocs = append(heredocs, doc)
			words = append(words, "<<")
			i = end
			continue
		}
		if c == '<' || c == '>' || c == '&' || c >= '0' && c <= '9' {
			end, redirect, ok := scan.shellScopeRedirection(source, i)
			if redirect {
				if !ok {
					return false
				}
				// Retain the redirect as one opaque token. It blocks literal
				// Bun prefixes without consuming a function-keyword position.
				words = append(words, source[i:end])
				i = end
				continue
			}
		}
		if c == '(' {
			end, ok := scan.shellExpansion(source, i, false)
			if !ok {
				return false
			}
			words = append(words, source[i:end])
			i = end
			continue
		}
		if c == '&' && i+1 < len(source) && source[i+1] == '|' {
			// zsh's disown operator terminates a background job; its pipe
			// spelling must not make the next newline continue a pipeline.
			words = append(words, "&")
			i += 2
			continue
		}
		// Single pipes, redirects, and grouping do not introduce command prefixes.
		if strings.ContainsRune("|&)", rune(c)) {
			words = append(words, source[i:i+1])
			i++
			continue
		}
		word, end, ok := scan.shellWord(source, i)
		if !ok {
			return false
		}
		if len(cases) > 0 {
			switch cases[len(cases)-1] {
			case shellCaseWord:
				cases[len(cases)-1] = shellCaseIn
				words = append(words, word)
				i = end
				continue
			case shellCaseIn:
				if word != "in" {
					return false
				}
				cases[len(cases)-1] = shellCasePattern
				words = append(words, word)
				i = end
				continue
			}
		}
		if word == "esac" && len(cases) > 0 && shellFunctionKeywordPrefix(words, word) {
			cases = cases[:len(cases)-1]
		}
		if word == "[[" && shellFunctionKeywordPrefix(words, word) {
			// Conditional logical operators combine expressions, not shell
			// commands. Keep the whole condition in its reserved-word position.
			end, ok = scan.shellOpaqueScope(source, end, ']', shellConditional, false)
			if !ok {
				return false
			}
			words = append(words, source[i:end])
			i = end
			continue
		}
		// Empty-parameter function headers are structural, even after syntax
		// outside our command-prefix subset (case arms, background jobs, or
		// zsh modifiers and multiple names). Never expose their bodies.
		// Disambiguate the optional keyword at its own command boundary.
		keyword := word == "function" && shellFunctionKeywordPrefix(words, word)
		if !shellAssignment(word) {
			var definition bool
			end, definition, ok = scan.shellFunctionDefinition(source, end, keyword)
			if !ok {
				return false
			}
			if definition {
				// zsh treats all names in this command prefix as declarations.
				// Preserve only preceding pipeline/background command evidence.
				words = words[:shellFunctionPrefixStart(words)]
				if len(words) > 0 && words[len(words)-1] == "|" {
					// Its right-hand command is complete, so a following
					// newline cannot continue this pipeline.
					words[len(words)-1] = ""
				}
				i = end
				continue
			}
		}
		if word == "case" && shellFunctionKeywordPrefix(words, word) {
			cases = append(cases, shellCaseWord)
			words = append(words, word)
			i = end
			continue
		}
		words = append(words, word)
		i = end
	}
	if len(heredocs) != 0 || len(cases) != 0 {
		return false
	}
	finish()
	return found
}

type shellCasePhase byte

const (
	shellCaseWord shellCasePhase = iota
	shellCaseIn
	shellCasePattern
	shellCaseBody
)

// shellCasePatternEnd skips an arm's pattern, including an optional opening
// parenthesis. Its words are data, even when they spell reserved words.
func (scan *shellScanner) shellCasePatternEnd(source string, i int) (int, bool, bool) {
	start := true
	depth := 0
	for i < len(source) {
		c := source[i]
		if c == ' ' || c == '\t' || c == '\n' {
			i++
			continue
		}
		if c == '#' {
			for i < len(source) && source[i] != '\n' {
				i++
			}
			continue
		}
		if next := shellContinuationEnd(source, i); next != i {
			i = next
			continue
		}
		switch c {
		case '(':
			if !start {
				depth++
			}
			start = false
			i++
		case ')':
			i++
			if depth == 0 {
				return i, false, true
			}
			depth--
		case '|':
			start = false
			i++
		case ';', '&', '<', '>':
			return i, false, false
		default:
			word, end, ok := scan.shellWord(source, i)
			if !ok || end == i {
				return end, false, false
			}
			if start && word == "esac" {
				return end, true, true
			}
			start = false
			i = end
		}
	}
	return i, false, false
}

// shellContinuationEnd skips only unquoted physical continuations. Callers
// apply it at token boundaries, never to quoted words or heredoc bodies.
func shellContinuationEnd(source string, i int) int {
	for i+1 < len(source) && source[i] == '\\' && source[i+1] == '\n' {
		i += 2
	}
	return i
}

func shellNameEnd(word string) int {
	named := false
	for i := 0; i < len(word); {
		i = shellContinuationEnd(word, i)
		if i == len(word) {
			break
		}
		nameChar := word[i] >= 'a' && word[i] <= 'z' || word[i] >= 'A' && word[i] <= 'Z' || word[i] == '_' || named && word[i] >= '0' && word[i] <= '9'
		if !nameChar {
			return i
		}
		named = true
		i++
	}
	if !named {
		return 0
	}
	return len(word)
}

func shellAssignment(word string) bool {
	end := shellNameEnd(word)
	return end > 0 && end < len(word) && word[end] == '='
}

type shellSubscript struct {
	end int
	ok  bool
}

// A scanner belongs to one source string, including all of its nested scopes.
// Subscript offsets are therefore sufficient cache keys.
type shellScanner struct {
	subscripts map[int]shellSubscript
}

// shellAssignmentSubscript skips an array key only when followed by = or +=.
// Adjacent bracket groups are ordinary glob syntax unless they end in an
// assignment operator; multidimensional assignments remain unsupported.
func (scan *shellScanner) shellAssignmentSubscript(source string, open int) (int, bool, bool) {
	end, arithmetic := scan.shellOpaqueScope(source, open+1, ']', shellArithmetic, false)
	ambiguous := false
	if !arithmetic {
		var ok bool
		end, ambiguous, ok = shellGlobClassEnd(source, open)
		if !ok {
			return end, false, false
		}
	}
	multiple := false
	for {
		after := shellContinuationEnd(source, end)
		operator := after
		if operator < len(source) && source[operator] == '+' {
			operator = shellContinuationEnd(source, operator+1)
		}
		if operator < len(source) && source[operator] == '=' {
			if !arithmetic || multiple || shellContinuationEnd(source, open+1) == end-1 {
				return end, false, false
			}
			return operator + 1, true, true
		}
		if after < len(source) && source[after] == '[' {
			multiple = true
			next, ok := scan.shellOpaqueScope(source, after+1, ']', shellArithmetic, false)
			if !ok {
				var nestedAmbiguous bool
				next, nestedAmbiguous, ok = shellGlobClassEnd(source, after)
				ambiguous = ambiguous || nestedAmbiguous
				arithmetic = false
			}
			if !ok {
				return next, false, false
			}
			end = next
			continue
		}
		// A bare name-shaped nested key with a missing outer ] can also
		// spell a glob class. Without an ordinary word suffix, retain the
		// conservative malformed-assignment interpretation.
		if ambiguous && (after == len(source) || strings.ContainsRune(" \t\n;&|()<>", rune(source[after]))) {
			return end, false, false
		}
		return end, false, true
	}
}

// shellGlobClassEnd reads a flat bracket expression, not arithmetic nesting.
// The ambiguity result distinguishes literal bracket classes from incomplete
// nested array keys. Quoted or expanded class contents remain conservative.
func shellGlobClassEnd(source string, open int) (int, bool, bool) {
	i := shellContinuationEnd(source, open+1)
	if i < len(source) && (source[i] == '!' || source[i] == '^') {
		i = shellContinuationEnd(source, i+1)
	}
	if i < len(source) && source[i] == ']' {
		i = shellContinuationEnd(source, i+1)
	}
	ambiguous := false
	for i < len(source) {
		c := source[i]
		next := shellContinuationEnd(source, i+1)
		if c == ']' {
			return i + 1, ambiguous, true
		}
		if strings.ContainsRune(" \t\n;&|()<>\\'\"$`", rune(c)) {
			return i, false, false
		}
		if c == '[' {
			if next < len(source) && strings.ContainsRune(":.=", rune(source[next])) {
				delimiter := source[next]
				i = shellContinuationEnd(source, next+1)
				for i < len(source) {
					next = shellContinuationEnd(source, i+1)
					if source[i] == delimiter && next < len(source) && source[next] == ']' {
						i = shellContinuationEnd(source, next+1)
						break
					}
					if strings.ContainsRune(" \t\n;&|()<>\\'\"$`", rune(source[i])) {
						return i, false, false
					}
					i = next
				}
				continue
			}
			ambiguous = ambiguous || next == len(source) || source[next] != ']'
		}
		i = next
	}
	return i, false, false
}

func (scan *shellScanner) shellWord(source string, i int) (string, int, bool) {
	var word strings.Builder
	var quote byte
	for i < len(source) {
		c := source[i]
		next := i + 1
		if c == '$' || c == '<' || c == '>' {
			next = shellContinuationEnd(source, next)
		}
		if quote == 0 && (c == '<' || c == '>') && next < len(source) && source[next] == '(' {
			end, ok := scan.shellOpaque(source, next+1, ')')
			if !ok {
				return "", end, false
			}
			word.WriteString(source[i:end])
			i = end
			continue
		}
		if quote == 0 && c == '[' && word.Len() > 0 && shellNameEnd(word.String()) == word.Len() {
			// Array assignment keys have their own quote and expansion scopes.
			// Their separators are data, not boundaries between commands.
			end, assignment, ok := scan.shellAssignmentSubscript(source, i)
			if !ok {
				return "", end, false
			}
			if assignment {
				word.WriteString(source[i:end])
				i = end
				continue
			}
		}
		if quote == 0 && strings.ContainsRune(" \t\n;&|()<>", rune(c)) {
			break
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
		if quote != '\'' && (c == '`' || c == '$' && next < len(source) && (source[next] == '(' || source[next] == '{' || source[next] == '[')) {
			var end int
			var ok bool
			if c == '$' {
				end, ok = scan.shellExpansion(source, next, quote == '"')
			} else {
				end, ok = scan.shellOpaque(source, i+1, '`')
			}
			if !ok {
				return "", i, false
			}
			word.WriteString(source[i:end])
			i = end
			continue
		}
		if c == '\'' || c == '"' {
			switch quote {
			case 0:
				quote = c
			case c:
				quote = 0
			}
		}
		word.WriteByte(c)
		i++
	}
	return word.String(), i, quote == 0
}

// shellFunctionPrefixStart excludes preceding pipeline/background commands and
// case patterns from a structural declaration's prefix.
func shellFunctionPrefixStart(words []string) int {
	// These operators delimit function-keyword positions even though they
	// are not supported prefixes for recognizing literal Bun commands.
	// Inspect only the suffix, so printf's ordinary "function" argument
	// remains an argument after a pipeline, background job, or case pattern.
	for i := len(words) - 1; i >= 0; i-- {
		parenthesizedPattern := strings.HasPrefix(words[i], "(") && strings.HasSuffix(words[i], ")") &&
			(i == 0 || i >= 3 && words[i-3] == "case" && words[i-1] == "in" && shellFunctionKeywordPrefix(words[:i-3], "case"))
		if words[i] == "|" || words[i] == "&" || words[i] == ")" || parenthesizedPattern {
			return i + 1
		}
	}
	return 0
}

// Reserved words, redirections, and command modifiers can prefix the function
// keyword without becoming supported literal Bun command prefixes.
// next is the pending reserved word, so a named coprocess can establish its
// case-pattern or conditional scope before that opener enters words.
func shellFunctionKeywordPrefix(words []string, next string) bool {
	words = words[shellFunctionPrefixStart(words):]
	for i := 0; i < len(words); i++ {
		word := words[i]
		switch word {
		case "time":
			if i+1 < len(words) && words[i+1] == "-p" {
				i++
			}
			if i+1 < len(words) && words[i+1] == "--" {
				i++
			}
		case "command", "builtin", "exec":
			for i+1 < len(words) && strings.HasPrefix(words[i+1], "-") {
				i++
				if words[i] == "--" {
					break
				}
				if word == "command" && strings.ContainsAny(words[i], "vV") {
					return false // Query operands are not command positions.
				}
				if word == "exec" && words[i] == "-a" && i+1 < len(words) {
					i++ // exec's alternate argv[0]
				}
			}
		case "repeat":
			if i+1 == len(words) {
				return false
			}
			i++ // zsh's repeat count precedes the command.
		case "for", "select":
			// Without an explicit word list, do directly follows the
			// iterator name; it need not follow a command separator.
			if i+2 < len(words) && words[i+2] == "do" {
				i += 2
				continue
			}
			if word == "select" {
				return false
			}
			fallthrough
		case "foreach":
			if word == "for" && i+1 < len(words) && strings.HasPrefix(words[i+1], "(") {
				header := words[i+1]
				second := shellContinuationEnd(header, 1)
				if second < len(header) && header[second] == '(' && strings.HasSuffix(header, "))") {
					i++ // The arithmetic short form has no iterator names.
					continue
				}
			}
			// zsh's short loops allow multiple iterator names before the
			// parenthesized word list, without a following do keyword.
			start := i + 1
			for i+1 < len(words) && !strings.HasPrefix(words[i+1], "(") {
				i++
			}
			if i < start || i+1 == len(words) || !strings.HasSuffix(words[i+1], ")") {
				return false
			}
			i++
		case "if", "elif", "while", "until":
			// zsh's short form accepts a possibly negated parenthesized
			// or [[ ... ]] condition directly before a brace group.
			condition := i + 1
			for condition < len(words) && words[condition] == "!" {
				condition++
			}
			if condition < len(words) {
				header := words[condition]
				if strings.HasPrefix(header, "[[") && strings.HasSuffix(header, "]]") ||
					strings.HasPrefix(header, "(") && strings.HasSuffix(header, ")") {
					i = condition
				}
			}
		case "}":
			// Short conditional branches and zsh's always cleanup can
			// follow a completed brace group in the same command prefix.
			if i+1 == len(words) || words[i+1] != "else" && words[i+1] != "elif" && words[i+1] != "always" {
				return false
			}
		case "coproc":
			// Bash permits a name before any compound shell command,
			// not before an ordinary command and its arguments.
			if i+1 < len(words) {
				compound := next
				if i+2 < len(words) {
					compound = words[i+2]
				}
				switch compound {
				case "{", "if", "while", "until", "for", "select", "case", "[[":
					i++
				default:
					if strings.HasPrefix(compound, "(") && strings.HasSuffix(compound, ")") ||
						strings.HasPrefix(compound, "[[") && strings.HasSuffix(compound, "]]") {
						i++
					}
				}
			}
		case "then", "else", "do", "always", "!", "{", "noglob", "nocorrect":
		default:
			scan := shellScanner{}
			end, redirect, ok := scan.shellScopeRedirection(word, 0)
			if !redirect || !ok || end != len(word) {
				return false
			}
		}
	}
	return true
}

// Only empty parameter lists and brace/subshell bodies are supported. Reject
// other compound bodies rather than treating their internal separators as
// top-level commands.
func (scan *shellScanner) shellFunctionDefinition(source string, i int, keyword bool) (int, bool, bool) {
	skipSpace := func(i int) int {
		for i < len(source) {
			if source[i] == ' ' || source[i] == '\t' {
				i++
			} else if next := shellContinuationEnd(source, i); next != i {
				i = next
			} else {
				break
			}
		}
		return i
	}
	i = skipSpace(i)
	if keyword {
		name, end, ok := scan.shellWord(source, i)
		if !ok || name == "" {
			return end, true, false
		}
		i = skipSpace(end)
	}
	if i < len(source) && source[i] == '(' {
		end := skipSpace(i + 1)
		if end >= len(source) || source[end] != ')' {
			return i, keyword, !keyword
		}
		i = end + 1
	} else if !keyword {
		return i, false, true
	}
	for {
		i = skipSpace(i)
		if i < len(source) && source[i] == '\n' {
			i++
		} else if i < len(source) && source[i] == '#' {
			for i < len(source) && source[i] != '\n' {
				i++
			}
		} else {
			break
		}
	}
	if i < len(source) && source[i] == '(' {
		end, ok := scan.shellOpaque(source, i+1, ')')
		return end, true, ok
	}
	if i < len(source) && source[i] == '{' && shellTokenEnd(source, i+1) {
		end, ok := scan.shellOpaqueScope(source, i+1, '}', shellFunction, false)
		return end, true, ok
	}
	return i, true, false
}

type shellScope byte

const (
	shellCommand shellScope = iota
	shellParameter
	shellArithmetic
	shellFunction
	shellConditional
)

func shellTokenEnd(source string, i int) bool {
	i = shellContinuationEnd(source, i)
	return i == len(source) || strings.ContainsRune(" \t\n;&|()<>", rune(source[i]))
}

func (scan *shellScanner) shellExpansion(source string, open int, doubleQuoted bool) (int, bool) {
	if source[open] == '[' {
		return scan.shellOpaqueScope(source, open+1, ']', shellArithmetic, false)
	}
	if source[open] == '{' {
		return scan.shellOpaqueScope(source, open+1, '}', shellParameter, doubleQuoted)
	}
	second := shellContinuationEnd(source, open+1)
	if second < len(source) && source[second] == '(' {
		end, ok := scan.shellOpaqueScope(source, second+1, ')', shellArithmetic, false)
		end = shellContinuationEnd(source, end)
		if !ok || end >= len(source) || source[end] != ')' {
			return end, false
		}
		return end + 1, true
	}
	return scan.shellOpaque(source, open+1, ')')
}

func shellCompoundStart(source string, i int) bool {
	for _, word := range [...]string{"case", "if", "then", "elif", "else", "fi", "for", "select", "while", "until", "do", "done", "function", "time", "coproc", "repeat", "foreach", "!"} {
		end := i
		matched := true
		for j := range len(word) {
			end = shellContinuationEnd(source, end)
			if end >= len(source) || source[end] != word[j] {
				matched = false
				break
			}
			end++
		}
		if matched && shellTokenEnd(source, end) {
			return true
		}
	}
	return false
}

// shellOpaque keeps each substitution's quote scope separate from its caller.
// Command scopes reject unsupported compound grammar and heredocs instead of
// guessing where they end. Arithmetic and parameter contents are not commands.
func (scan *shellScanner) shellOpaque(source string, i int, close byte) (int, bool) {
	return scan.shellOpaqueScope(source, i, close, shellCommand, false)
}

// Locate the operator after a parameter name and optional arithmetic subscript.
// The subscript has its own quote scope even inside a double-quoted expansion.
// Unknown parameter heads remain opaque to the ordinary parameter scanner.
func (scan *shellScanner) shellParameterPrefix(source string, i int) (int, bool, bool) {
	i = shellContinuationEnd(source, i)
	if i < len(source) && source[i] == '!' {
		i = shellContinuationEnd(source, i+1)
	}
	if i < len(source) && source[i] == '#' {
		next := shellContinuationEnd(source, i+1)
		if next < len(source) {
			c := source[next]
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || strings.ContainsRune("@*?$!-", rune(c)) {
				i = next // Length operator; ${#} itself is a special parameter.
			}
		}
	}
	start := i
	for i < len(source) {
		c := source[i]
		nameChar := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
		if !nameChar {
			break
		}
		i = shellContinuationEnd(source, i+1)
	}
	if i == start && i < len(source) && strings.ContainsRune("@*?$!#-", rune(source[i])) {
		i = shellContinuationEnd(source, i+1)
	}
	if i == start {
		return start, false, true
	}
	if i < len(source) && source[i] == '[' {
		end, ok := scan.shellOpaqueScope(source, i+1, ']', shellArithmetic, false)
		if !ok {
			return end, false, false
		}
		i = shellContinuationEnd(source, end)
	}
	return i, i < len(source) && strings.ContainsRune("#%/^,", rune(source[i])), true
}

// A leading redirection does not consume a compound command's keyword
// position in zsh. Skip its target without interpreting it as a command.
func (scan *shellScanner) shellScopeRedirection(source string, i int) (int, bool, bool) {
	start := i
	combined := i < len(source) && source[i] == '&'
	if combined {
		i = shellContinuationEnd(source, i+1)
		if i == len(source) || source[i] != '>' {
			return start, false, true
		}
	} else {
		for i < len(source) && source[i] >= '0' && source[i] <= '9' {
			i = shellContinuationEnd(source, i+1)
		}
		if i == len(source) || source[i] != '<' && source[i] != '>' {
			return start, false, true
		}
	}
	operator := source[i]
	i = shellContinuationEnd(source, i+1)
	if i < len(source) && operator == '<' && source[i] == '<' {
		return i, true, false // Heredocs need a command grammar.
	}
	if !combined && i < len(source) && source[i] == '(' {
		// A process substitution is a word component, not a redirect.
		// Its suffix and quotes must retain the same word boundary.
		return start, false, true
	}
	if i < len(source) && operator == '>' && source[i] == '>' {
		i = shellContinuationEnd(source, i+1)
	}
	clobber := operator == '>'
	if i < len(source) && (!combined && source[i] == '&' || operator == '<' && source[i] == '>' || operator == '>' && source[i] == '|') {
		clobber = clobber && source[i] != '|'
		i = shellContinuationEnd(source, i+1)
	}
	if clobber && i < len(source) && source[i] == '!' {
		// zsh's clobber suffix belongs to the redirect, not its target.
		// A leading redirect must preserve commandStart.
		i = shellContinuationEnd(source, i+1)
	}
	for i < len(source) {
		if source[i] == ' ' || source[i] == '\t' {
			i++
		} else if next := shellContinuationEnd(source, i); next != i {
			i = next
		} else {
			break
		}
	}
	word, end, ok := scan.shellWord(source, i)
	return end, true, ok && word != ""
}

func (scan *shellScanner) shellOpaqueScope(source string, i int, close byte, scope shellScope, doubleQuoted bool) (int, bool) {
	if scope != shellArithmetic || close != ']' {
		return scan.shellScanScope(source, i, close, scope, doubleQuoted)
	}
	// Arithmetic subscript callers always start with doubleQuoted=false,
	// even when the surrounding parameter or shell word is double quoted.
	if subscript, found := scan.subscripts[i]; found {
		return subscript.end, subscript.ok
	}
	end, ok := scan.shellScanScope(source, i, close, scope, doubleQuoted)
	if scan.subscripts == nil {
		scan.subscripts = make(map[int]shellSubscript)
	}
	// Keep successful nested matches too: ordinary words may revisit every
	// opening bracket in a suffix already inspected by assignment lookahead.
	scan.subscripts[i] = shellSubscript{end: end, ok: ok}
	return end, ok
}

func (scan *shellScanner) shellScanScope(source string, i int, close byte, scope shellScope, doubleQuoted bool) (int, bool) {
	var quote byte
	parameterBraces := 0
	patternQuotes := false
	if scope == shellParameter {
		end, pattern, ok := scan.shellParameterPrefix(source, i)
		if !ok {
			return end, false
		}
		if end > i {
			i = end
			patternQuotes = doubleQuoted && pattern
			if i < len(source) && source[i] == ':' {
				offset := shellContinuationEnd(source, i+1)
				if offset < len(source) && !strings.ContainsRune("-+=?", rune(source[offset])) {
					// Substring offsets/lengths are arithmetic, including
					// quoted array subscripts whose text can contain }.
					return scan.shellOpaqueScope(source, offset, close, shellArithmetic, false)
				}
			}
		}
	}
	// Continuations do not create word boundaries; escaped characters and
	// quoted or expanded words do not turn a following hash into a comment.
	wordBoundary := true
	commandStart := true
	wordStart := i
	for i < len(source) {
		if wordBoundary {
			wordStart = i
		}
		c := source[i]
		next := shellContinuationEnd(source, i+1)
		if c == '\\' && quote != '\'' {
			if i+1 == len(source) {
				return i, false
			}
			if source[i+1] != '\n' {
				wordBoundary = false
				commandStart = false
			}
			i += 2
			continue
		}
		// Backticks terminate before parsing the inner command's quotes,
		// including $' spellings. Other scopes retain their own quote state.
		if close == '`' {
			if c == '`' {
				return i + 1, true
			}
			i++
			continue
		}
		if quote == 0 && c == '$' {
			if next < len(source) && source[next] == '\'' {
				if doubleQuoted && !patternQuotes {
					// Bash's extended_quote, older Bash, and zsh disagree
					// about ANSI quotes in double-quoted default operands.
					// Reject that ambiguity rather than exposing its text.
					return i, false
				}
				end, ok := shellANSIQuote(source, next+1, nil)
				if !ok {
					return end, false
				}
				wordBoundary = false
				commandStart = false
				i = end
				continue
			}
		}
		// zsh balances bare braces inside parameter words, unlike Bash.
		// Keep that entire region opaque rather than exposing text after
		// the first closing brace as commands. Unbalanced input is rejected.
		if scope == shellParameter && quote == 0 {
			if c == '{' {
				parameterBraces++
			} else if c == '}' && parameterBraces > 0 {
				parameterBraces--
				i++
				continue
			}
		}
		if scope == shellConditional && close == ']' && quote == 0 && c == ']' {
			if wordBoundary && next < len(source) && source[next] == ']' && shellTokenEnd(source, next+1) {
				return next + 1, true
			}
		} else if quote == 0 && c == close {
			if scope != shellFunction || wordBoundary && shellTokenEnd(source, i+1) {
				return i + 1, scope != shellFunction || commandStart
			}
		}
		if (scope == shellCommand || scope == shellFunction || scope == shellConditional) && quote == 0 {
			if scope != shellConditional && commandStart && wordBoundary && c == '[' && next < len(source) && source[next] == '[' && shellTokenEnd(source, next+1) {
				end, ok := scan.shellOpaqueScope(source, next+1, ']', shellConditional, false)
				if !ok {
					return end, false
				}
				i = end
				wordBoundary = false
				commandStart = false
				continue
			}
			if (c == '<' || c == '>') && next < len(source) && source[next] == '(' {
				_, end, ok := scan.shellWord(source, i)
				if !ok {
					return end, false
				}
				i = end
				wordBoundary = false
				commandStart = false
				continue
			}
		}
		if (scope == shellCommand || scope == shellFunction) && quote == 0 && (wordBoundary || c == '<' || c == '>' || c == '&') {
			end, redirect, ok := scan.shellScopeRedirection(source, i)
			if !ok {
				return end, false
			}
			if redirect {
				i = end
				wordBoundary = true
				continue
			}
		}
		if (scope == shellCommand || scope == shellFunction) && quote == 0 && wordBoundary {
			if c == '{' && shellTokenEnd(source, i+1) {
				return i, false
			}
			if commandStart && (c >= 'a' && c <= 'z' || c == '!') && shellCompoundStart(source, i) {
				return i, false
			}
		}
		if (scope == shellCommand || scope == shellFunction) && quote == 0 && c == '[' &&
			wordStart < i && shellNameEnd(source[wordStart:i]) == i-wordStart {
			end, assignment, ok := scan.shellAssignmentSubscript(source, i)
			if !ok {
				return end, false
			}
			if assignment {
				i = end
				wordBoundary = false
				commandStart = false
				continue
			}
		}
		if quote != '\'' && (c == '`' || c == '$' && next < len(source) && (source[next] == '(' || source[next] == '{' || source[next] == '[') || scope != shellParameter && quote == 0 && (c == '(' || scope == shellArithmetic && c == '[')) {
			var end int
			var ok bool
			switch c {
			case '$':
				end, ok = scan.shellExpansion(source, next, doubleQuoted || quote == '"')
			case '`':
				end, ok = scan.shellOpaque(source, i+1, '`')
			default:
				nestedScope := shellCommand
				switch scope {
				case shellArithmetic:
					nestedScope = shellArithmetic
				case shellConditional:
					nestedScope = shellConditional
				}
				nestedClose := byte(')')
				if c == '[' {
					nestedClose = ']'
				}
				end, ok = scan.shellOpaqueScope(source, i+1, nestedClose, nestedScope, false)
			}
			i = end
			if !ok {
				return i, false
			}
			wordBoundary = c == '('
			commandStart = false
			continue
		}
		// Parameter-default text is opaque expansion content, not a command
		// scope: its hashes, parentheses, and redirection text are literal.
		if (scope == shellCommand || scope == shellFunction) && quote == 0 && c == '#' && wordBoundary {
			for i < len(source) && source[i] != '\n' {
				i++
			}
			continue
		}
		if quote == 0 && strings.ContainsRune("\n;|&", rune(c)) {
			commandStart = true
		} else if quote != 0 || !strings.ContainsRune(" \t", rune(c)) {
			commandStart = false
		}
		wordBoundary = quote == 0 && strings.ContainsRune(" \t\n;|&()<>", rune(c))
		// Default operands retain zsh's literal apostrophes under double
		// quoting; Bash patterns have their own single-quote scope. Nested
		// commands still start fresh rather than inheriting either.
		if c == '"' || c == '\'' && (!doubleQuoted || patternQuotes) {
			switch quote {
			case 0:
				quote = c
			case c:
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

func (scan *shellScanner) shellHeredocHeader(source string, i int) (shellHeredoc, int, bool) {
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
		if quote != '\'' && c == '$' {
			start := shellContinuationEnd(source, i+1)
			if quote == 0 && start < len(source) && source[start] == '"' {
				// Locale translation can change the delimiter. Do not guess
				// where its body ends from the untranslated source spelling.
				return doc, start, false
			}
			if start < len(source) && (source[start] == '(' || source[start] == '{' || source[start] == '[') {
				end, ok := scan.shellExpansion(source, start, quote == '"')
				if !ok || strings.ContainsAny(source[start:end], "'\"`\\") {
					return doc, end, false
				}
				// Heredoc delimiters do not perform command, parameter, or arithmetic expansion.
				// Keep this entire token, including spaces and nested delimiters.
				// Nested quotes differ between Bash and zsh even inside double
				// quotes; reject them rather than exposing an early terminator.
				delimiter.WriteByte('$')
				delimiter.WriteString(source[start:end])
				hasDelimiter = true
				i = end
				continue
			}
			if quote == 0 && start < len(source) && source[start] == '\'' {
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
		if quote != '\'' && c == '`' {
			end, ok := scan.shellOpaque(source, i+1, '`')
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

// shellANSIQuote locates $'...' quoting without interpreting shell syntax.
// A non-nil delimiter decodes only shared Bash/zsh escapes for heredoc matching;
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
			case 'u', 'U', 'c':
				// Unicode and control escapes differ across shells or versions.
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
				if i < end && source[i] == '{' {
					return end + 1, false
				}
				digits := 0
				value := byte(0)
				for i < end && digits < 2 {
					digit, ok := shellHexDigit(source[i])
					if !ok {
						break
					}
					value = value*16 + digit
					i++
					digits++
				}
				if digits == 0 {
					return end + 1, false
				}
				c = value
			default:
				// Bash retains the backslash for unknown escapes; zsh does not.
				return end + 1, false
			}
		}
		// Bash truncates at NUL, while zsh can retain it in the delimiter.
		if c == 0 {
			return end + 1, false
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
		firstLine := true
		ambiguousTabs := false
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
			// Bash can strip tabs again after an empty continued prefix;
			// zsh strips only the first physical line. Reject a terminator
			// relying on that difference, not unrelated continued body text.
			if stripTabs {
				ambiguousTabs = ambiguousTabs || !firstLine && strings.HasPrefix(line, "\t")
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
			firstLine = false
			if !continued {
				break
			}
		}
		if matched == len(doc.delimiter) {
			return i, !ambiguousTabs
		}
	}
	return i, false
}
