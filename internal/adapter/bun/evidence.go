package bun

import (
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

type evidenceToken struct {
	kind           byte // identifier, string, number, template boundary, punctuation, or opaque literal
	text           string
	control        bool
	lineBefore     bool
	statementStart bool // starts a statement, rather than continuing the previous token
	property       bool
	operand        bool // an operand may start here, before this token
	async          bool // async parameter list or arrow, for its following body
	shift          bool // first angle of a split runtime << operator
	template       int  // token width of a complete template, including its final boundary
	interpolation  bool // opening punctuation for a template's expression/type
	functionBody   bool // declared function/method implementation, not a type literal
	typeArrow      bool // erased function type, not a runtime lexical scope
	typeQuery      bool // identifier/private-name chain rooted in a typeof query
	typeParameters bool // closing parameter list of an erased function type
	typeLiteral    bool // erased member container, including a pending type argument
}

// importsBunTests works on lexical tokens, so comments can separate tokens but
// strings, templates, and regular expressions cannot supply executable syntax.
func importsBunTests(source, filename string) bool {
	// Bun's default JSX loaders apply to .js/.jsx and .tsx, but not
	// .mjs/.cjs or TypeScript's non-JSX extensions.
	ext := filepath.Ext(filename)
	jsx := ext == ".js" || ext == ".jsx" || ext == ".tsx"
	typescript := ext == ".ts" || ext == ".tsx" || ext == ".mts" || ext == ".cts"
	mode := evidenceMode{jsx: jsx, typescript: typescript}
	tokens, _, _ := scanModuleEvidence(source, mode, false, nil)
	var types evidenceTypes
	var parenStarts []int
	if typescript {
		types = cacheEvidenceTypes(tokens)
	}
	for i, token := range tokens {
		if token.kind != 'i' || token.property || token.text != "import" && token.text != "export" && token.text != "require" {
			continue
		}
		if i > 0 && (tokens[i-1].text == "." || tokens[i-1].text == "?." || tokens[i-1].text == "#") {
			continue
		}
		j := i + 1
		isModule := func(index int) bool {
			return index < len(tokens) && tokens[index].kind == 's' && tokens[index].text == "bun:test"
		}
		if token.text == "require" {
			start := i
		callee:
			for j < len(tokens) {
				// Prefix assertions erase only their type, not an arbitrary
				// runtime callee. Keep their opener in the group boundary check.
				for typescript && !jsx && start > 0 && tokens[start-1].text == ">" && start <= len(types.starts) && types.starts[start-1] > 0 {
					open := types.starts[start-1] - 1
					if !tokens[open].operand {
						break
					}
					start = open
				}
				next := tokens[j]
				if next.statementStart {
					break callee
				}
				switch {
				case next.text == "?.":
					j++
				case typescript && next.text == "!" && !next.lineBefore:
					j++
				case j < len(types.arguments) && next.text == "<" && types.arguments[j] > 0:
					j = types.arguments[j] + 1
				case typescript && j < len(types.assertions) && (next.text == "as" || next.text == "satisfies") && types.assertions[j] > j+1:
					j = types.assertions[j]
				case next.text == ")" && start > 0 && tokens[start-1].text == "(":
					if parenStarts == nil {
						parenStarts = evidenceParenStarts(tokens)
					}
					if parenStarts[j] != start || !tokens[start-1].operand || start > 1 && tokens[start-2].control {
						break callee
					}
					// Only transparent, balanced callee parentheses count:
					// (require), not f(require), if(require), or (other, require).
					start--
					j++
				default:
					break callee
				}
			}
		}
		if token.text != "export" && j < len(tokens) && tokens[j].kind == 'p' && tokens[j].text == "(" && !tokens[j].statementStart {
			if end := evidenceModuleArgumentEnd(tokens, types, j+1, typescript); end > 0 && end < len(tokens) &&
				moduleCallEnds(tokens, types.arguments, end, token.text == "import") {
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

// Balanced groups, erased assertions, and postfix non-null assertions preserve
// a module literal's value. The type cache skips assertions once, without
// rescanning nested groups or accepting runtime expressions around the literal.
func evidenceModuleArgumentEnd(tokens []evidenceToken, types evidenceTypes, i int, typescript bool) int {
	depth := 0
	for i < len(tokens) {
		if tokens[i].kind == 'p' && tokens[i].text == "(" {
			depth++
			i++
		} else if typescript && tokens[i].text == "<" && tokens[i].operand && i < len(types.arguments) && types.arguments[i] > i {
			i = types.arguments[i] + 1
		} else {
			break
		}
	}
	if i >= len(tokens) || tokens[i].kind != 's' || tokens[i].text != "bun:test" {
		return 0
	}
	i++
	for i < len(tokens) {
		switch {
		case typescript && tokens[i].text == "!" && !tokens[i].lineBefore:
			i++
		case typescript && i < len(types.assertions) && types.assertions[i] > i+1:
			i = types.assertions[i]
		case depth > 0 && tokens[i].kind == 'p' && tokens[i].text == ")":
			depth--
			i++
		default:
			if depth != 0 {
				return 0
			}
			return i
		}
	}
	if depth != 0 {
		return 0
	}
	return i
}

// import() accepts one optional options expression. Bun's require() ignores
// additional arguments, including spreads. Both permit a trailing comma.
func moduleCallEnds(tokens []evidenceToken, typeEnds []int, i int, options bool) bool {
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
	if i >= len(tokens) || options && tokens[i].text == "..." {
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
		if text == "<" && i < len(typeEnds) && typeEnds[i] > 0 {
			end := typeEnds[i]
			assertion := tokens[i].operand
			generic := i > start && (tokens[i-1].kind == 'i' || tokens[i-1].text == ")" || tokens[i-1].text == "]" || tokens[i-1].text == "?." || tokens[i-1].text == "!" || tokens[i-1].text == ">")
			continuation := tokens[end+1]
			if assertion || generic && evidenceInstantiationContinuation(continuation) {
				i = end
				continue
			}
		}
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
				if i == start {
					return false
				}
				if i+1 < len(tokens) && tokens[i+1].text == ")" {
					return true
				}
				if options {
					return false
				}
				start = i + 1
			}
		case ";":
			if len(closing) == 0 {
				return false
			}
		}
	}
	return false
}

// Operators and postfixes can continue a TypeScript instantiation expression.
// Other identifiers instead indicate the right operand of a comparison.
func evidenceInstantiationContinuation(token evidenceToken) bool {
	if token.shift {
		return true
	}
	if token.kind == 't' {
		return true // a tagged template, including its flattened interpolations
	}
	switch token.text {
	case "(", ")", "]", "}", ",", ".", "?.", "[", "!", ";", "/", "%", "+", "-", "*", "&", "|", "^", "&&", "||", "??", "?", ":", "=", "<=", "<<", "as", "satisfies", "instanceof", "in":
		return true
	}
	return false
}

// Resolve a pending arrow scope before lexing the next operand. A bare
// identifier or literal after '>' instead belongs to a runtime comparison.
func evidenceInstantiationContinuesSource(source string, i int) bool {
	if i == len(source) {
		return true
	}
	switch source[i] {
	case '`', '(', ')', ']', '}', ',', '.', '?', '[', '!', ';', '/', '%', '*', '&', '|', '^', ':', '=':
		return true
	case '<':
		return i+1 < len(source) && (source[i+1] == '=' || source[i+1] == '<')
	}
	name, _, valid := evidenceIdentifier(source, i)
	return valid && (name == "as" || name == "satisfies" || name == "instanceof" || name == "in")
}

// Resolve transparent callee groups after all template/JSX expression tokens
// have joined the stream. Cached indexes stay valid across container offsets.
func evidenceParenStarts(tokens []evidenceToken) []int {
	starts := make([]int, len(tokens))
	var local [16]int
	stack := local[:0]
	for i, token := range tokens {
		if token.kind != 'p' {
			continue
		}
		switch token.text {
		case "(":
			stack = append(stack, i+1)
		case ")":
			if n := len(stack); n > 0 {
				starts[i] = stack[n-1]
				stack = stack[:n-1]
			}
		}
	}
	return starts
}

type evidenceTypes struct {
	arguments  []int
	starts     []int // one-based opening angle, indexed by its closing angle
	assertions []int // exclusive type end after as/satisfies
}

// Cache balanced type candidates, including failed ones, in one pass. Runtime
// operators invalidate enclosing candidates without rescanning their suffixes.
// A reverse pass then shares type suffixes between erased assertion callees.
func cacheEvidenceTypes(tokens []evidenceToken) evidenceTypes {
	var types evidenceTypes
	var groups []int
	hasAssertions := false
	for _, token := range tokens {
		if token.kind == 'i' && (token.text == "as" || token.text == "satisfies") {
			hasAssertions = true
			break
		}
	}
	type delimiter struct {
		index       int
		text        string
		invalid     int
		conditional bool
		mapped      bool
	}
	var stack []delimiter
	var memberEnds []int
	invalid, angles := 0, 0
	for i, token := range tokens {
		typeMember := len(stack) > 0 && stack[len(stack)-1].text == "{" && tokens[stack[len(stack)-1].index].typeLiteral
		if token.kind != 'p' {
			if typeMember {
				markEvidenceTypeMember(tokens, i, &memberEnds)
			}
			if token.kind == 'x' {
				invalid++ // opaque runtime literals, including regular expressions
			}
			if token.kind == 't' && evidenceRuntimeTypeTag(tokens, i) {
				invalid++
			}
			if token.kind == 'i' && !token.property && !evidenceQualifiedTypeMember(tokens, i) {
				mappedKey := token.text == "in" && len(stack) >= 2 && stack[len(stack)-1].text == "[" && stack[len(stack)-2].text == "{"
				if mappedKey {
					stack[len(stack)-1].mapped = true
				}
				remapping := token.text == "as" && len(stack) > 0 && stack[len(stack)-1].mapped
				assertion := (token.text == "as" || token.text == "satisfies") && i > 0 &&
					evidenceCompletedType(tokens[i-1]) && !remapping
				if token.text == "extends" && len(stack) > 0 {
					stack[len(stack)-1].conditional = true
				}
				if assertion || token.text == "instanceof" || token.text == "delete" || token.text == "in" && !mappedKey || evidenceRuntimeTypeOperand(tokens, i, typeMember, &memberEnds) {
					invalid++
				}
			}
			continue
		}
		switch token.text {
		case "<":
			if types.arguments == nil {
				types.arguments = make([]int, len(tokens))
				types.starts = make([]int, len(tokens))
			}
			stack = append(stack, delimiter{index: i, text: token.text, invalid: invalid})
			angles++
		case "(", "[", "{":
			// Calls are expressions, unlike grouped types, function type
			// parameters, and the import() form of a type query.
			if token.text == "(" && evidenceRuntimeTypeCall(tokens, i) {
				invalid++
			}
			if token.text == "{" && token.functionBody {
				invalid++
			}
			if hasAssertions || types.arguments != nil {
				if hasAssertions && groups == nil {
					groups = make([]int, len(tokens))
				}
				stack = append(stack, delimiter{index: i, text: token.text, invalid: invalid})
			}
		case ">", ")", "]", "}":
			open := "<"
			switch token.text {
			case ")":
				open = "("
			case "]":
				open = "["
			case "}":
				open = "{"
			}
			// Comparisons may leave unmatched angles inside real delimiters.
			if open != "<" {
				for len(stack) > 0 && stack[len(stack)-1].text == "<" {
					angles--
					stack = stack[:len(stack)-1]
				}
			}
			if len(stack) == 0 || stack[len(stack)-1].text != open {
				if open == "<" {
					invalid++ // a runtime '>' inside a real delimiter
				}
				continue
			}
			d := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if open == "<" {
				angles--
			}
			if d.invalid == invalid {
				if open == "<" && i > d.index+1 && i+1 < len(tokens) {
					types.arguments[d.index] = i
					types.starts[i] = d.index + 1
				} else if open != "<" && hasAssertions {
					groups[d.index] = i
				}
			}
		case "?":
			// Conditional types need extends at this delimiter depth.
			// Otherwise '?' is only an optional member/parameter/tuple.
			conditional := len(stack) > 0 && stack[len(stack)-1].conditional
			optional := i+1 < len(tokens) && (tokens[i+1].text == ":" || tokens[i+1].text == "," ||
				tokens[i+1].text == "]" || tokens[i+1].text == ")" ||
				(tokens[i+1].text == "(" || tokens[i+1].text == "<") && i > 0 && tokens[i-1].property)
			if !conditional && !optional {
				invalid++
			}
		case ";":
			if len(stack) > 0 && stack[len(stack)-1].text == "<" {
				invalid++
			}
		case "=":
			// Defaults belong to nested type parameters (or a leading
			// generic function type), not to an outer runtime comparison.
			parameter := len(stack) > 0 && stack[len(stack)-1].text == "<" &&
				(angles >= 2 || tokens[stack[len(stack)-1].index].operand ||
					stack[len(stack)-1].index > 0 && (tokens[stack[len(stack)-1].index-1].text == "as" || tokens[stack[len(stack)-1].index-1].text == "satisfies"))
			if !parameter {
				invalid++
			}
		case "+", "-":
			// A minus is also legal on a numeric literal type; neither
			// multiplication nor runtime subtraction is type syntax.
			mapped := len(stack) > 0 && stack[len(stack)-1].text == "{" && i+1 < len(tokens) &&
				(tokens[i+1].text == "readonly" || tokens[i+1].text == "?")
			if !mapped && !(token.text == "-" && evidenceNegativeType(tokens, i)) {
				invalid++
			}
		case "...":
			// Rest belongs to tuple elements and function parameters, never
			// object types. An object spread instead supplies runtime syntax.
			if len(stack) > 0 && stack[len(stack)-1].text == "{" {
				invalid++
			}
		case "=>":
			if !token.typeArrow && (token.async || i > 0 && tokens[i-1].kind == 'i') {
				invalid++
			}
		case "#":
			if evidenceRuntimePrivateAccess(tokens[:i]) {
				invalid++
			}
		case "*", "/", "%", "^", "~", "<=", "&&", "||", "??", "!", "++", "--", "?.":
			invalid++
		}
		if len(stack) > 0 && stack[len(stack)-1].text == "{" && tokens[stack[len(stack)-1].index].typeLiteral {
			markEvidenceTypeMember(tokens, i, &memberEnds)
		}
	}
	if !hasAssertions {
		return types
	}
	// Each suffix is evaluated once. Balanced type containers and generics are
	// skipped using the forward cache, so many assertions share rather than
	// repeatedly scan a long type.
	types.assertions = make([]int, len(tokens))
	suffixes := make([]int, len(tokens)+1)
	conditionalEnds := make([]int, len(tokens))
	for i := len(tokens) - 1; i >= 0; i-- {
		token := tokens[i]
		next := i + 1
		allowed := token.kind == 'i' && (evidenceQualifiedTypeMember(tokens, i) ||
			token.text != "as" && token.text != "satisfies" && token.text != "instanceof" && token.text != "in" && token.text != "delete") ||
			token.kind == 's' || token.kind == 'n'
		if token.kind == 't' && token.template > 0 && !evidenceRuntimeTypeTag(tokens, i) {
			next, allowed = i+token.template, true
		}
		if token.kind == 'p' {
			switch token.text {
			case ".", "|", "&", "=>":
				allowed = true
			case "#":
				allowed = i+1 < len(tokens) && evidenceTypeQueryMember(tokens, i+1)
			case "-":
				allowed = evidenceNegativeType(tokens, i)
			case "(", "[", "{":
				if groups[i] > 0 {
					next, allowed = groups[i]+1, true
				}
			case "<":
				if types.arguments[i] > 0 {
					next, allowed = types.arguments[i]+1, true
				}
			}
		}
		if token.text == "?" {
			if colon := suffixes[i+1]; colon > i+1 && colon < len(tokens) && tokens[colon].text == ":" && suffixes[colon+1] > colon+1 {
				conditionalEnds[i] = suffixes[colon+1]
			}
		}
		if token.text == "extends" {
			if question := suffixes[i+1]; question < len(tokens) && conditionalEnds[question] > 0 {
				next = conditionalEnds[question]
			}
		}
		if allowed {
			suffixes[i] = max(next, suffixes[next])
		}
		if token.kind == 'i' && !evidenceQualifiedTypeMember(tokens, i) && (token.text == "as" || token.text == "satisfies") {
			types.assertions[i] = suffixes[i+1]
			// Adjacent erased assertions share the same terminal boundary.
			// Type queries can themselves mention require, so walking every
			// remaining assertion for each such identifier would be quadratic.
			if end := types.assertions[i]; end > i+1 && end < len(tokens) && types.assertions[end] > end+1 {
				types.assertions[i] = types.assertions[end]
			}
		}
	}
	return types
}

func evidenceRuntimeTypeCall(tokens []evidenceToken, i int) bool {
	if i == 0 || tokens[i].property {
		return false
	}
	previous := tokens[i-1]
	if previous.kind != 'i' {
		// A completed grouped expression or computed access followed by
		// arguments is a runtime call, not a grouped/function type.
		// Computed type-member declarations are marked by the scanner.
		return (previous.text == ")" || previous.text == "]") && !previous.property
	}
	if previous.property {
		return false
	}
	switch tokens[i-1].text {
	case "new", "abstract", "keyof", "readonly", "extends", "is", "import":
		return false
	}
	return true
}

func evidenceCompletedType(token evidenceToken) bool {
	if token.kind == 'i' {
		return !evidenceTypeContinues(token.text, "", false) && token.text != "as" && token.text != "satisfies"
	}
	return token.kind == 's' || token.kind == 'n' || token.kind == 'b' ||
		token.text == ")" || token.text == "]" || token.text == "}" || token.text == ">"
}

// Mark the next member before interpreting a completed type keyword as a
// runtime unary operator. Closed type containers use the same boundary rule.
func markEvidenceTypeMember(tokens []evidenceToken, i int, memberEnds *[]int) {
	if i+1 < len(tokens) && tokens[i+1].lineBefore && evidenceCompletedType(tokens[i]) &&
		evidenceTypeMemberStart(tokens, i+1, memberEnds) {
		tokens[i+1].property = true
	}
}

// Newline-separated type members need no semicolon or return annotation.
// Delimiter ends distinguish complete signatures from runtime operands; cache
// them only when a call, method, or index boundary actually needs them.
func evidenceTypeMemberStart(tokens []evidenceToken, i int, memberEnds *[]int) bool {
	if i+1 >= len(tokens) {
		return false
	}
	// Modifiers precede the actual property/method name. Mark that name too,
	// so its parameter list is not mistaken for a runtime call.
	for tokens[i].kind == 'i' && (tokens[i].text == "readonly" || tokens[i].text == "get" || tokens[i].text == "set") &&
		i+2 < len(tokens) && (tokens[i+1].kind == 'i' || tokens[i+1].kind == 's' || tokens[i+1].kind == 'n' || tokens[i+1].text == "[") {
		i++
	}
	nameEnd := i
	parameters := i
	if tokens[i].kind == 'i' || tokens[i].kind == 's' || tokens[i].kind == 'n' {
		next := tokens[i+1].text
		if next == ":" || next == "?" {
			tokens[i].property = true
			return true
		}
		parameters++
	}
	if tokens[parameters].text != "(" && tokens[parameters].text != "<" && tokens[parameters].text != "[" {
		return false
	}
	evidenceTypeDelimiterEnds(tokens, memberEnds)
	if tokens[parameters].text == "[" {
		nameEnd = (*memberEnds)[parameters]
		if nameEnd <= parameters || nameEnd+1 >= len(tokens) {
			return false
		}
		if tokens[nameEnd+1].text == ":" {
			tokens[i].property = true
			tokens[nameEnd].property = true
			return true
		}
		parameters = nameEnd + 1
		if tokens[parameters].text == "?" {
			parameters++
		}
		if parameters >= len(tokens) || tokens[parameters].text != "(" && tokens[parameters].text != "<" {
			return false
		}
	}
	if tokens[parameters].text == "<" {
		end := (*memberEnds)[parameters]
		if end <= parameters || end+1 >= len(tokens) || tokens[end+1].text != "(" {
			return false
		}
		parameters = end + 1
	}
	end := (*memberEnds)[parameters]
	if end <= parameters || end+1 >= len(tokens) {
		return false
	}
	next := tokens[end+1]
	if next.text == ":" || tokens[parameters].text != "[" &&
		(next.text == "}" || next.text == ";" || next.text == "," || next.lineBefore) {
		tokens[i].property = true
		tokens[nameEnd].property = true
		return true
	}
	return false
}

func evidenceTypeDelimiterEnds(tokens []evidenceToken, memberEnds *[]int) {
	if *memberEnds != nil {
		return
	}
	ends := make([]int, len(tokens))
	var local [16]int
	stack := local[:0]
	for index, token := range tokens {
		if token.kind != 'p' {
			continue
		}
		switch token.text {
		case "(", "<", "[", "{":
			stack = append(stack, index)
		case ")", ">", "]", "}":
			if n := len(stack); n > 0 {
				open := tokens[stack[n-1]].text
				if open == "(" && token.text == ")" || open == "<" && token.text == ">" ||
					open == "[" && token.text == "]" || open == "{" && token.text == "}" {
					ends[stack[n-1]] = index
					stack = stack[:n-1]
				}
			}
		}
	}
	*memberEnds = ends
}

// A template can stand alone as a literal type, but cannot be applied to a
// preceding type. Adjacent expression endings instead make it a runtime tag.
func evidenceRuntimeTypeTag(tokens []evidenceToken, i int) bool {
	if i == 0 {
		return false
	}
	previous := tokens[i-1]
	if previous.kind == 'i' {
		if evidenceQualifiedTypeMember(tokens, i-1) {
			return true // a keyword property is still a runtime tag
		}
		switch previous.text {
		case "as", "satisfies", "keyof", "readonly", "extends", "infer", "is", "in":
			return false
		}
		return true
	}
	return previous.kind == 's' || previous.kind == 'n' || previous.kind == 'b' ||
		previous.text == ")" || previous.text == "]" || previous.text == "}" || previous.text == ">"
}

// Contextual names are valid types on their own. Unary expression operands
// cannot follow them in a type; type operators and delimiters still can.
func evidenceRuntimeTypeOperand(tokens []evidenceToken, i int, typeMember bool, memberEnds *[]int) bool {
	if i+1 >= len(tokens) || i > 0 && tokens[i-1].text == "." {
		return false
	}
	next := tokens[i+1]
	switch tokens[i].text {
	case "class":
		return true // class expressions are never erased type operands
	case "import":
		return next.text == "." // import.meta has no erased type form
	case "super":
		return (i == 0 || tokens[i-1].text != "typeof") && (next.text == "." || next.text == "[")
	case "yield", "await":
		if next.text == "is" && i > 0 && (tokens[i-1].text == "=>" || tokens[i-1].text == "asserts") {
			return false // a predicate parameter name, not a runtime operand
		}
		if tokens[i].text == "yield" && next.text == "*" {
			return true
		}
		fallthrough
	case "void":
		if next.text == "{" {
			return true // an object operand, never an adjacent type
		}
		if next.text == "<" {
			if tokens[i].text == "void" {
				return true // void cannot name a generic type
			}
			// Contextual await/yield may name generic types. An assertion
			// instead has an executable operand after its closing angle.
			evidenceTypeDelimiterEnds(tokens, memberEnds)
			end := (*memberEnds)[i+1]
			if end > i+1 && end+1 < len(tokens) {
				operand := tokens[end+1]
				if typeMember && operand.lineBefore && evidenceTypeMemberStart(tokens, end+1, memberEnds) {
					return false
				}
				return operand.kind == 's' || operand.kind == 'n' || operand.kind == 'x' || operand.kind == 't' ||
					operand.kind == 'i' && operand.text != "extends" && operand.text != "is" ||
					operand.text == "(" || operand.text == "{" || operand.text == "<"
			}
		}
		return !next.property && (next.kind == 'n' || next.kind == 's' || next.kind == 'x' ||
			next.kind == 'i' && next.text != "extends")
	case "typeof":
		return next.kind != 'i'
	case "new":
		return next.text != "(" && next.text != "<"
	}
	return false
}

// Keyword properties in qualified queries are names, not runtime operators.
// The scanner carries the query root across the receiver in constant time.
func evidenceTypeQueryMember(tokens []evidenceToken, i int) bool {
	return tokens[i].typeQuery && i > 0 &&
		(tokens[i-1].text == "." || tokens[i-1].text == "?." || tokens[i-1].text == "#")
}

// Namespace-qualified types accept IdentifierName segments, including keywords,
// without requiring a typeof query. Optional/private access remains query-only.
func evidenceQualifiedTypeMember(tokens []evidenceToken, i int) bool {
	return i > 0 && tokens[i-1].text == "." || evidenceTypeQueryMember(tokens, i)
}

// A private access is runtime syntax unless its receiver belongs to a typeof
// query. Carry that query bit through identifier chains while lexing instead
// of rescanning arbitrarily long qualified receivers for every private name.
func evidenceRuntimePrivateAccess(tokens []evidenceToken) bool {
	n := len(tokens)
	return n >= 2 && (tokens[n-1].text == "." || tokens[n-1].text == "?.") && !tokens[n-2].typeQuery
}

func evidenceNegativeType(tokens []evidenceToken, i int) bool {
	return i+1 < len(tokens) && tokens[i+1].kind == 'n' && evidenceNegativeTypeHead(tokens, i)
}

func evidenceNegativeTypeHead(tokens []evidenceToken, i int) bool {
	if i == 0 {
		return false
	}
	if tokens[i-1].interpolation {
		return true
	}
	switch tokens[i-1].text {
	case "<", ",", "|", "&", "(", "[", ":", "=", "?", "=>", "extends", "in", "is", "as", "satisfies", "keyof":
		return true
	case "readonly":
		return !tokens[i-1].typeQuery && (i < 2 ||
			tokens[i-2].text != "." && tokens[i-2].text != "?." && tokens[i-2].text != "#")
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
	control           bool
	functionBody      bool
	forLoop           bool
	generator         bool
	async             bool
	declaration       bool
	scopeOrder        int
	scopeIndex        int // nearest function parameter scope, or -1
	typeSyntax        bool
	parameterType     bool // a runtime parameter's erased annotation, before its default
	typeParameterHead byte // n: name, m: modifier or name, b: binding, p: pattern, t: annotation; zero: grouped type
	braceDepth        int
	bracketDepth      int
	angleDepth        int
}

// A function type's parameter list can resemble a grouped return type. Track
// its head while scanning rather than consuming a pending implementation at
// every arrow in that return annotation.
func markEvidenceTypeParameter(paren *evidenceParen, token evidenceToken) {
	if paren.typeParameterHead == 0 && token.text != "," {
		return
	}
	switch token.text {
	case ",":
		paren.typeParameterHead = 'n'
		paren.parameterType = false
	case ":":
		if paren.typeParameterHead == 'b' || paren.typeParameterHead == 'm' || paren.typeParameterHead == 'p' || paren.typeParameterHead == 't' {
			paren.typeParameterHead = 't'
			paren.parameterType = true
		} else {
			paren.typeParameterHead = 0
		}
	case "?":
		if paren.typeParameterHead == 'm' {
			paren.typeParameterHead = 'b' // '?' rules out another modifier or binding
		} else if paren.typeParameterHead != 'b' && paren.typeParameterHead != 't' {
			paren.typeParameterHead = 0
		}
	case "=":
		paren.typeParameterHead = 0
		paren.parameterType = false
	case "...":
		if paren.typeParameterHead != 'n' && paren.typeParameterHead != 't' {
			paren.typeParameterHead = 0
		}
	case "{", "[":
		if paren.typeParameterHead == 'n' {
			paren.typeParameterHead = 'p'
		} else if paren.typeParameterHead != 't' {
			paren.typeParameterHead = 0
		}
	default:
		if (paren.typeParameterHead == 'n' || paren.typeParameterHead == 'm') && token.kind == 'i' {
			paren.typeParameterHead = 'b'
			switch token.text {
			case "public", "private", "protected", "readonly":
				// Keep contextual modifiers tentative without identifying
				// the owning constructor. Ordinary parameter names still
				// take ':'/'?' annotations or an '=' default; only another
				// identifier can extend a parameter-property modifier chain.
				paren.typeParameterHead = 'm'
			}
		} else if paren.typeParameterHead != 't' {
			paren.typeParameterHead = 0
		}
	}
}

// Objects and function/class expressions end an expression; statement blocks
// and declarations instead permit a following regular-expression literal.
type evidenceBrace struct {
	statement       bool
	regexpAfter     bool
	parenDepth      int
	bracketDepth    int
	angleDepth      int
	classBody       bool
	memberHead      bool
	methodHead      bool
	fieldType       bool
	mappedKeyDepth  int
	initialized     bool
	functionBody    bool
	generator       bool
	methodGenerator bool
	async           bool
	methodAsync     bool
	decorator       bool
	scopeOrder      int
	scopeIndex      int // nearest function body scope, or -1
	typeSyntax      bool
}

// A member name can be an identifier or a literal. At a class-body newline,
// only a name which cannot continue a completed field initializer starts a
// new member; calls, computed accesses, operators, and unfinished operands do
// not acquire a spurious method body.
func markEvidenceMember(braces []evidenceBrace, parens, brackets, angles int, tokens []evidenceToken, token *evidenceToken, needsOperand bool) bool {
	if len(braces) == 0 {
		return false
	}
	brace := &braces[len(braces)-1]
	if brace.statement && !brace.classBody || brace.parenDepth != parens || brace.bracketDepth != brackets || brace.angleDepth != angles {
		return false
	}
	if brace.decorator {
		if needsOperand || token.text == "as" || token.text == "satisfies" {
			return false
		}
		brace.decorator = false
		brace.memberHead = true
	}
	if !brace.memberHead && brace.classBody && token.lineBefore && !needsOperand {
		continuation := token.text == "as" || token.text == "satisfies" || token.text == "instanceof" || token.text == "in"
		if len(tokens) > 0 {
			previous := tokens[len(tokens)-1].text
			continuation = continuation || previous == "." || previous == "?." || previous == "#"
		}
		if !continuation {
			brace.memberHead = true
		}
	}
	if !brace.memberHead {
		return false
	}
	token.property = true
	brace.fieldType = false
	brace.initialized = false
	brace.methodAsync = brace.methodHead && (brace.methodAsync ||
		len(tokens) > 0 && tokens[len(tokens)-1].property && tokens[len(tokens)-1].text == "async" && !token.lineBefore)
	brace.methodHead = true
	return true
}

type evidenceClass struct {
	braceDepth   int
	parenDepth   int
	bracketDepth int
	declaration  bool
	classBody    bool
	angleDepth   int
	typeSyntax   bool
}

type evidenceConditional struct {
	braceDepth   int
	parenDepth   int
	bracketDepth int
}

// The matching colon closes only concise arrows introduced in its consequent.
// An arrow which owns the entire conditional retains its lexical scope.
type evidenceTernary struct {
	evidenceConditional
	arrowDepth int
}

type evidenceDecorator struct {
	evidenceConditional
	declaration bool
}

type evidenceArrow struct {
	evidenceConditional
	angleDepth int
	async      bool
	scopeOrder int
}

// A function's parameter list can be followed by a nested return type before
// its real body. Only a brace at the recorded depths may consume this state.
type evidenceFunctionBody struct {
	braceDepth   int
	parenDepth   int
	bracketDepth int
	angleDepth   int
	declaration  bool
	returnType   bool
	generator    bool
	async        bool
	arrow        bool
}

type evidenceTypeAlias struct {
	braceDepth   int
	parenDepth   int
	bracketDepth int
	angleDepth   int
	stage        byte // name, equals, or type
}

// Candidate instantiations are tracked alongside delimiter depths, not by
// rescanning each '<' suffix. Invalid runtime operators invalidate all pending
// candidates in constant time.
type evidenceInstantiation struct {
	evidenceConditional
	invalid    int
	async      bool
	typeSyntax bool // a confirmed generic function type inside these arguments
	arrowDepth int
	arrows     []evidenceArrow // scope before a potentially erased comma
}

func identifierStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$' || c >= 128
}

func identifierPart(c byte) bool {
	return identifierStart(c) || c >= '0' && c <= '9'
}

// Keep ordinary identifiers as source slices. Only escaped identifiers need
// decoding, and only Unicode escapes are legal in JavaScript identifiers.
func evidenceIdentifier(source string, start int) (string, int, bool) {
	if start >= len(source) || !identifierStart(source[start]) && source[start] != '\\' {
		return "", start, false
	}
	i := start
	var decoded strings.Builder
	partStart := start
	escaped := false
	for i < len(source) {
		if source[i] != '\\' {
			if evidenceWhitespace(source[i:]) > 0 || !identifierPart(source[i]) {
				break
			}
			i++
			continue
		}
		if i+2 >= len(source) || source[i+1] != 'u' {
			return "", i + 1, false
		}
		end := i + 6
		digits := i + 2
		braced := source[digits] == '{'
		if braced {
			digits++
			end = digits
			for end < len(source) && source[end] != '}' {
				end++
			}
			if end == len(source) {
				return "", end, false
			}
		}
		if end > len(source) || digits == end {
			return "", min(end, len(source)), false
		}
		var r rune
		for j := digits; j < end; j++ {
			var digit byte
			switch h := source[j]; {
			case h >= '0' && h <= '9':
				digit = h - '0'
			case h >= 'a' && h <= 'f':
				digit = h - 'a' + 10
			case h >= 'A' && h <= 'F':
				digit = h - 'A' + 10
			default:
				return "", end, false
			}
			r = r*16 + rune(digit)
			if r > utf8.MaxRune {
				return "", end, false
			}
		}
		valid := r == '$' || r == '_' || unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) || unicode.Is(unicode.Properties["Other_ID_Start"], r)
		if i > start {
			valid = valid || unicode.IsDigit(r) || unicode.In(r, unicode.Mn, unicode.Mc, unicode.Pc) || r == '\u200c' || r == '\u200d' || unicode.Is(unicode.Properties["Other_ID_Continue"], r)
		}
		if !valid {
			return "", end, false
		}
		decoded.WriteString(source[partStart:i])
		decoded.WriteRune(r)
		i = end
		if braced {
			i++
		}
		partStart = i
		escaped = true
	}
	if escaped {
		decoded.WriteString(source[partStart:i])
		return decoded.String(), i, true
	}
	return source[start:i], i, true
}

// Contextual declaration words are also ordinary expression identifiers.
// Retain a pending body only when a declaration name actually follows.
func evidenceDeclarationHead(source string, i int, keyword string) bool {
	i = skipJSXTrivia(source, i)
	if keyword == "global" {
		return i < len(source) && source[i] == '{'
	}
	if i >= len(source) {
		return false
	}
	if keyword == "let" && (source[i] == '[' || source[i] == '{') {
		return true
	}
	if keyword == "module" && (source[i] == '\'' || source[i] == '"') {
		i = skipEvidenceQuote(source, i)
	} else {
		name, end, valid := evidenceIdentifier(source, i)
		if !valid || name == "" || keyword == "let" && (name == "in" || name == "instanceof") {
			return false
		}
		i = end
	}
	if keyword == "let" || keyword == "interface" || keyword == "enum" {
		return true
	}
	i = skipJSXTrivia(source, i)
	if keyword == "type" {
		return i < len(source) && (source[i] == '=' || source[i] == '<')
	}
	return i < len(source) && (source[i] == '{' || source[i] == '.')
}

// Unlike let/const, using remains an ordinary contextual identifier unless a
// same-line binding and declaration separator follow it.
func evidenceUsingBinding(source string, i int) bool {
	start := skipJSXTrivia(source, i)
	if start >= len(source) || strings.ContainsAny(source[i:start], "\r\n\u2028\u2029") {
		return false
	}
	name, end, valid := evidenceIdentifier(source, start)
	if !valid || name == "" {
		return false
	}
	end = skipJSXTrivia(source, end)
	if end >= len(source) {
		return false
	}
	if source[end] == ':' || source[end] == '=' {
		return true
	}
	name, _, valid = evidenceIdentifier(source, end)
	return valid && name == "of"
}

func evidenceTypeContinues(previous, next string, needsOperand bool) bool {
	if needsOperand && previous != ">" || next == "extends" || next == "is" {
		return true
	}
	switch previous {
	case ".", "?.", "keyof", "typeof", "readonly", "infer", "unique", "new", "abstract", "asserts", "extends", "is":
		return true
	}
	return false
}

type evidenceMode struct {
	jsx         bool
	typescript  bool
	scope       evidenceScope
	jsxFailures map[evidenceJSXFailure]struct{}
}

// All recursive scanners retain suffixes of the same source. Cache failed JSX
// starts by suffix length and lexical goal, not scope order: nested generic
// function types otherwise retry the same failed JSX suffix at every '<'.
type evidenceJSXFailure struct {
	remaining int
	async     bool
	generator bool
}

// Scope order distinguishes nested parameter lists, concise arrows, and
// function bodies even when they share delimiter depths. Expression containers
// inherit this lexical goal, while any inner function establishes a newer one.
type evidenceScope struct {
	order     int
	async     bool
	generator bool
}

func evidenceCurrentMode(mode evidenceMode, braces []evidenceBrace, parens []evidenceParen, arrows []evidenceArrow) evidenceMode {
	scope := mode.scope
	if scope.order == 0 {
		scope.async = true // top-level await
	}
	if n := len(braces); n > 0 && braces[n-1].scopeIndex >= 0 {
		b := &braces[braces[n-1].scopeIndex]
		if b.scopeOrder > scope.order {
			scope = evidenceScope{order: b.scopeOrder, async: b.async, generator: b.generator}
		}
	}
	if n := len(parens); n > 0 && parens[n-1].scopeIndex >= 0 {
		p := &parens[parens[n-1].scopeIndex]
		if p.scopeOrder > scope.order {
			scope = evidenceScope{order: p.scopeOrder, async: p.async, generator: p.generator}
		}
	}
	if n := len(arrows); n > 0 && arrows[n-1].scopeOrder > scope.order {
		a := arrows[n-1]
		scope = evidenceScope{order: a.scopeOrder, async: a.async}
	}
	mode.scope = scope
	return mode
}

// Template and JSX text are opaque, but their expression containers contain
// executable code. Separate their tokens so syntax cannot bridge literals.
func scanModuleEvidence(source string, mode evidenceMode, stopAtBrace bool, accumulated []evidenceToken) ([]evidenceToken, int, bool) {
	// Keep lexical lookbehind local to this expression, but grow the complete
	// stream so nested containers never copy their tokens into each ancestor.
	base := len(accumulated)
	tokens := accumulated[base:]
	appendToken := func(token evidenceToken) {
		accumulated = append(accumulated, token)
		tokens = accumulated[base:]
	}
	var parens []evidenceParen
	var braces []evidenceBrace
	var classes []evidenceClass
	var conditionals []evidenceTernary
	var decorators []evidenceDecorator
	var arrows []evidenceArrow // concise bodies have no function brace
	scopeOrder := mode.scope.order
	bracketDepth := 0
	canStartRegexp := true
	statementExpected := !stopAtBrace
	var pendingFunction, functionDeclaration bool
	functionGenerator := false
	functionAsync := false
	functionAngleDepth := 0
	var functionBodies []evidenceFunctionBody
	var typeAlias evidenceTypeAlias
	var variable evidenceTypeAlias // n: needs binding, p: pattern, b: binding, t: annotation, i: initializer
	var enclosingVariables []evidenceTypeAlias
	var instantiations []evidenceInstantiation
	instantiationInvalid := 0
	typeAngles := 0
	genericArrowDepth := 0
	genericArrowAsync := false
	restrictedStatement := 0 // return/debugger/generator yield, break/continue, or their label
	typeAssertion := false
	assertionAngles := 0
	assertionParameters := false // an operand-position generic function type head
	prefixAssertionDepth := 0    // outer angle of a non-JSX prefix assertion
	var assertionBoundary evidenceTypeAlias
	lineBefore := false
	var moduleDeclaration evidenceTypeAlias // n: static module clause, x/f: open/closed export clause, e: module, a: attributes
	awaitUsing := false                     // await at a declaration boundary, not an arbitrary operand
	for i := 0; i < len(source); {
		if n := len(enclosingVariables); n > 0 {
			outer := enclosingVariables[n-1]
			if outer.braceDepth == len(braces) && outer.parenDepth == len(parens) &&
				outer.bracketDepth == bracketDepth && outer.angleDepth == typeAngles {
				variable = outer
				enclosingVariables = enclosingVariables[:n-1]
			}
		}
		c := source[i]
		if (i == 0 || i == len("\ufeff") && strings.HasPrefix(source, "\ufeff")) && strings.HasPrefix(source[i:], "#!") {
			for i < len(source) && evidenceLineTerminator(source[i:]) == 0 {
				i++
			}
			continue
		}
		if n := evidenceWhitespace(source[i:]); n > 0 {
			lineBefore = lineBefore || evidenceLineTerminator(source[i:]) > 0
			i += n
			continue
		}
		htmlClose := (lineBefore || len(tokens) == 0 && !stopAtBrace) && strings.HasPrefix(source[i:], "-->")
		if c == '/' && i+1 < len(source) && source[i+1] == '/' || htmlClose {
			// Bun accepts the legacy closing line comment, but not <!--.
			// Only a line boundary permits it; a-->b remains operators.
			if htmlClose {
				i += 3
			} else {
				i += 2
			}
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
			lineBefore = lineBefore || strings.ContainsAny(source[i:i+end+4], "\r\n\u2028\u2029")
			i += end + 4
			continue
		}
		if restrictedStatement != 0 {
			if lineBefore {
				canStartRegexp = true
				statementExpected = true
				restrictedStatement = 0
			} else if restrictedStatement == 2 && (identifierStart(c) || c == '\\') {
				restrictedStatement = 3
			} else {
				restrictedStatement = 0
			}
		}
		if moduleDeclaration.stage == 'f' &&
			!(strings.HasPrefix(source[i:], "from") && (i+4 == len(source) || !identifierPart(source[i+4]))) {
			moduleDeclaration.stage = 0 // a local export has no module specifier
		}
		if moduleDeclaration.stage == 'e' && lineBefore &&
			moduleDeclaration.braceDepth == len(braces) && moduleDeclaration.parenDepth == len(parens) &&
			moduleDeclaration.bracketDepth == bracketDepth {
			// A static module specifier ends a declaration, not a string
			// expression which can continue as division on the next line.
			canStartRegexp = true
			statementExpected = true
			attributes := func(keyword string) bool {
				return strings.HasPrefix(source[i:], keyword) &&
					(i+len(keyword) == len(source) || !identifierPart(source[i+len(keyword)]))
			}
			if !attributes("with") && !attributes("assert") {
				moduleDeclaration.stage = 0
			}
		}
		literalStart := c == '\'' || c == '"' || c >= '0' && c <= '9' ||
			c == '.' && i+1 < len(source) && source[i+1] >= '0' && source[i+1] <= '9'
		prefixStart := c == '!' && !strings.HasPrefix(source[i:], "!=") || c == '~' ||
			strings.HasPrefix(source[i:], "++") || strings.HasPrefix(source[i:], "--")
		parenStart := c == '(' && len(tokens) > 0 && tokens[len(tokens)-1].text != "import"
		if lineBefore && (c == '/' || literalStart || prefixStart || parenStart ||
			variable.stage == 'b' && (c == '[' || c == '`')) {
			for _, annotation := range []*evidenceTypeAlias{&typeAlias, &variable} {
				if (annotation.stage == 't' || annotation == &variable && annotation.stage == 'b') && !canStartRegexp &&
					annotation.braceDepth == len(braces) && annotation.parenDepth == len(parens) &&
					annotation.bracketDepth == bracketDepth && annotation.angleDepth == typeAngles {
					// These tokens cannot continue a completed type or an
					// uninitialized binding. import(...) types still continue.
					canStartRegexp = true
					statementExpected = true
					annotation.stage = 0
				}
			}
			if n := len(functionBodies); n > 0 {
				body := functionBodies[n-1]
				if (body.returnType || mode.typescript && body.declaration) && !canStartRegexp && body.braceDepth == len(braces) &&
					body.parenDepth == len(parens) && body.bracketDepth == bracketDepth && body.angleDepth == typeAngles {
					functionBodies = functionBodies[:n-1]
					canStartRegexp = true
					statementExpected = true
				}
			}
		}
		if lineBefore && !canStartRegexp && (literalStart || prefixStart) {
			// Literals and these prefix operators cannot continue a completed
			// concise body across a line terminator. Division, calls, tagged
			// templates, and binary operators can still continue its expression.
			for len(arrows) > 0 {
				top := arrows[len(arrows)-1]
				if top.braceDepth != len(braces) || top.parenDepth != len(parens) || top.bracketDepth != bracketDepth || top.angleDepth != typeAngles {
					break
				}
				arrows = arrows[:len(arrows)-1]
				canStartRegexp = true
				statementExpected = true
			}
		}
		bodyIndex := len(functionBodies) - 1
		bodyPending := bodyIndex >= 0 && functionBodies[bodyIndex].braceDepth == len(braces) &&
			functionBodies[bodyIndex].parenDepth == len(parens) && functionBodies[bodyIndex].bracketDepth == bracketDepth &&
			functionBodies[bodyIndex].angleDepth == typeAngles
		argumentType := false
		if n := len(instantiations); n > 0 {
			top := &instantiations[n-1]
			if top.invalid == instantiationInvalid && top.braceDepth == len(braces) &&
				top.parenDepth == len(parens) && top.bracketDepth == bracketDepth {
				if !top.typeSyntax && c == '<' && canStartRegexp && evidenceGenericFunctionType(source[i:]) {
					top.typeSyntax = true
				}
				argumentType = top.typeSyntax
			}
		}
		typeSyntax := mode.typescript && (argumentType || typeAngles > 0 || typeAssertion || typeAlias.stage == 't' || variable.stage == 't' ||
			bodyPending && functionBodies[bodyIndex].returnType ||
			len(parens) > 0 && (parens[len(parens)-1].typeSyntax || parens[len(parens)-1].parameterType) ||
			len(braces) > 0 && (braces[len(braces)-1].typeSyntax || braces[len(braces)-1].fieldType))
		asyncHead := mode.typescript && c == '<' && len(tokens) > 0 && tokens[len(tokens)-1].text == "async" &&
			tokens[len(tokens)-1].operand && !tokens[len(tokens)-1].property && !lineBefore
		genericArrow := mode.typescript && c == '<' && !typeSyntax && (canStartRegexp || asyncHead) && evidenceGenericArrow(source[i:])
		if mode.typescript && !mode.jsx && c == '<' && canStartRegexp && !typeSyntax && !genericArrow {
			// Until the closing angle this is erased syntax, including any
			// function-type arrows. Afterwards the real operand resumes in
			// the enclosing scope. A generic arrow's parameter list, if any,
			// is recognized normally after this same closing angle.
			prefixAssertionDepth = typeAngles + 1
			typeSyntax = true
		}
		if mode.jsx && c == '<' && canStartRegexp && !typeSyntax && !genericArrow {
			if mode.jsxFailures == nil {
				mode.jsxFailures = make(map[evidenceJSXFailure]struct{})
			}
			start := len(tokens)
			appendToken(evidenceToken{kind: 'x'})
			if expressions, consumed, ok := scanJSXEvidence(source[i:], evidenceCurrentMode(mode, braces, parens, arrows), accumulated); ok {
				accumulated = expressions
				appendToken(evidenceToken{kind: 'x'})
				i += consumed
				canStartRegexp = false
				statementExpected = false
				lineBefore = false
				continue
			}
			accumulated = accumulated[:base+start]
			tokens = accumulated[base:]
		}
		start := i
		token := evidenceToken{kind: 'p', lineBefore: lineBefore, operand: canStartRegexp, statementStart: statementExpected}
		lineBefore = false
		awaitUsingHead := awaitUsing
		awaitUsing = false
		parameterIndex := len(parens) - 1
		parameterLevel := parameterIndex >= 0 && parens[parameterIndex].braceDepth == len(braces) &&
			parens[parameterIndex].bracketDepth == bracketDepth && parens[parameterIndex].angleDepth == typeAngles
		switch {
		case c == '`':
			open := len(tokens)
			accumulated, i, _ = scanEvidenceTemplate(source, i, evidenceCurrentMode(mode, braces, parens, arrows), accumulated)
			tokens = accumulated[base:]
			if evidenceRuntimeTypeTag(tokens, open) {
				instantiationInvalid++
			}
			token.kind = 'b' // template boundary, unlike opaque runtime literals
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
			markEvidenceMember(braces, len(parens), bracketDepth, typeAngles, tokens, &token, canStartRegexp)
			canStartRegexp = false
			statementExpected = false
			if moduleDeclaration.stage == 'n' && moduleDeclaration.braceDepth == len(braces) &&
				moduleDeclaration.parenDepth == len(parens) && moduleDeclaration.bracketDepth == bracketDepth {
				moduleDeclaration.stage = 'e'
			}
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
			instantiationInvalid++
			canStartRegexp = false
			statementExpected = false
		case identifierStart(c) || c == '\\':
			var valid bool
			token.text, i, valid = evidenceIdentifier(source, start)
			token.kind = 'i'
			if !valid {
				token.kind = 'x'
				canStartRegexp = false
				statementExpected = false
				break
			}
			if (token.text == "import" || token.text == "export") && strings.Contains(source[start:i], "\\") {
				// Reserved module keywords cannot be spelled with escapes;
				// require is an ordinary identifier and can.
				token.kind = 'x'
				canStartRegexp = false
				statementExpected = false
				break
			}
			if n := len(tokens); n > 0 {
				previous := tokens[n-1]
				token.typeQuery = previous.kind == 'i' && previous.text == "typeof" && !previous.property &&
					(n < 2 || tokens[n-2].text != "." && tokens[n-2].text != "?." && tokens[n-2].text != "#") ||
					n >= 2 && (previous.text == "." || previous.text == "?.") && tokens[n-2].typeQuery ||
					n >= 3 && previous.text == "#" && (tokens[n-2].text == "." || tokens[n-2].text == "?.") && tokens[n-3].typeQuery
			}
			member := len(tokens) > 0 && (tokens[len(tokens)-1].text == "." || tokens[len(tokens)-1].text == "?." ||
				tokens[len(tokens)-1].text == "#" && len(tokens) > 1 && (tokens[len(tokens)-2].text == "." || tokens[len(tokens)-2].text == "?."))
			if member {
				canStartRegexp = false
				statementExpected = false
				break
			}
			if token.lineBefore && len(tokens) > 0 {
				previous := tokens[len(tokens)-1].text
				if typeAssertion && assertionBoundary.braceDepth == len(braces) && assertionBoundary.parenDepth == len(parens) &&
					assertionBoundary.bracketDepth == bracketDepth && assertionBoundary.angleDepth == typeAngles &&
					!evidenceTypeContinues(previous, token.text, canStartRegexp) {
					// A completed assertion cannot absorb the next statement's
					// await/yield as a type name. Unfinished types still continue.
					typeAssertion = false
				}
				// An identifier cannot continue a completed concise body except
				// for infix/type operators. ASI restores the enclosing scope.
				if !canStartRegexp && token.text != "as" && token.text != "satisfies" && token.text != "in" && token.text != "instanceof" {
					for len(arrows) > 0 {
						top := arrows[len(arrows)-1]
						if top.braceDepth != len(braces) || top.parenDepth != len(parens) || top.bracketDepth != bracketDepth || top.angleDepth != typeAngles {
							break
						}
						arrows = arrows[:len(arrows)-1]
						statementExpected = true
					}
				}
				for _, annotation := range []*evidenceTypeAlias{&typeAlias, &variable} {
					if (annotation.stage == 't' && !evidenceTypeContinues(previous, token.text, canStartRegexp) ||
						annotation == &variable && annotation.stage == 'b') && annotation.braceDepth == len(braces) &&
						annotation.parenDepth == len(parens) && annotation.bracketDepth == bracketDepth &&
						annotation.angleDepth == typeAngles {
						annotation.stage = 0
						statementExpected = true
					}
				}
				if n := len(functionBodies); n > 0 {
					body := functionBodies[n-1]
					if (body.returnType || mode.typescript && body.declaration) && body.braceDepth == len(braces) && body.parenDepth == len(parens) &&
						body.bracketDepth == bracketDepth && body.angleDepth == typeAngles &&
						!evidenceTypeContinues(previous, token.text, canStartRegexp) {
						// An ambient/overload signature can end at ASI instead
						// of consuming a later statement's brace as its body.
						functionBodies = functionBodies[:n-1]
						statementExpected = true
					}
				}
			}
			if mode.typescript && token.lineBefore && !canStartRegexp && len(braces) > 0 {
				brace := &braces[len(braces)-1]
				if !brace.statement && brace.parenDepth == len(parens) && brace.bracketDepth == bracketDepth &&
					brace.angleDepth == typeAngles {
					next := skipJSXTrivia(source, i)
					if next < len(source) && (source[next] == ':' || source[next] == '?' || source[next] == '(' || source[next] == '<') {
						// Type members can start at a newline without a separator;
						// contextual names here are not infix assertions.
						brace.memberHead = true
					}
				}
			}
			if markEvidenceMember(braces, len(parens), bracketDepth, typeAngles, tokens, &token, canStartRegexp) {
				canStartRegexp = false
				statementExpected = false
				break
			}
			// A declaration keyword cannot continue a completed expression.
			// Recover its statement context after ASI, but never turn every
			// newline into a boundary (division and calls may continue there).
			statementLevel := len(parens) == 0 && bracketDepth == 0
			if len(braces) > 0 {
				brace := braces[len(braces)-1]
				statementLevel = brace.statement && len(parens) == brace.parenDepth && bracketDepth == brace.bracketDepth
			}
			if token.lineBefore && !canStartRegexp && statementLevel {
				switch token.text {
				case "function", "class", "async", "export", "const", "let", "var", "if", "while", "for", "with", "switch", "try", "return", "debugger", "break", "continue":
					statementExpected = true
				case "await":
					statementExpected = evidenceCurrentMode(mode, braces, parens, arrows).scope.async
				}
				if mode.typescript && (token.text == "interface" || token.text == "enum" || token.text == "namespace" || token.text == "module" || token.text == "declare" || token.text == "abstract" ||
					token.text == "type" && evidenceDeclarationHead(source, i, token.text)) {
					statementExpected = true
				}
				if mode.typescript && token.text == "using" && evidenceUsingBinding(source, i) {
					statementExpected = true
				}
			}
			if typeAlias.stage == 'n' {
				typeAlias.stage = '='
			} else if mode.typescript && token.text == "type" && statementExpected && evidenceDeclarationHead(source, i, token.text) {
				typeAlias = evidenceTypeAlias{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth, angleDepth: typeAngles, stage: 'n'}
			} else if typeAlias.stage == 't' && statementExpected &&
				typeAlias.braceDepth == len(braces) && typeAlias.parenDepth == len(parens) && typeAlias.bracketDepth == bracketDepth {
				typeAlias.stage = 0
			}
			usingDeclaration := false
			if mode.typescript && token.text == "using" && (statementExpected || awaitUsingHead && !token.lineBefore ||
				len(parens) > 0 && parens[len(parens)-1].forLoop && len(tokens) > 0 && tokens[len(tokens)-1].text == "(") {
				// The declaration head is contextual; its binding must still
				// distinguish it from calls and ordinary using identifiers.
				usingDeclaration = evidenceUsingBinding(source, i)
			}
			awaitUsing = token.text == "await" && statementExpected && evidenceCurrentMode(mode, braces, parens, arrows).scope.async
			if variable.stage == 'n' {
				variable.stage = 'b'
			} else if statementExpected && (token.text == "const" || token.text == "var" ||
				token.text == "let" && evidenceDeclarationHead(source, i, token.text)) || usingDeclaration {
				if variable.stage != 0 && (variable.braceDepth != len(braces) || variable.parenDepth != len(parens) || variable.bracketDepth != bracketDepth) {
					enclosingVariables = append(enclosingVariables, variable)
				}
				variable = evidenceTypeAlias{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth, angleDepth: typeAngles, stage: 'n'}
			}
			if token.text == "import" && statementExpected {
				next := skipJSXTrivia(source, i)
				if next < len(source) && source[next] != '(' && source[next] != '.' {
					moduleDeclaration = evidenceTypeAlias{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth, stage: 'n'}
				}
			} else if token.text == "export" && statementExpected {
				next := skipJSXTrivia(source, i)
				if name, end, valid := evidenceIdentifier(source, next); valid && name == "type" {
					next = skipJSXTrivia(source, end)
				}
				if next < len(source) && (source[next] == '{' || source[next] == '*') {
					moduleDeclaration = evidenceTypeAlias{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth, stage: 'x'}
				}
			} else if (moduleDeclaration.stage == 'x' || moduleDeclaration.stage == 'f') && token.text == "from" &&
				moduleDeclaration.braceDepth == len(braces) && moduleDeclaration.parenDepth == len(parens) &&
				moduleDeclaration.bracketDepth == bracketDepth {
				moduleDeclaration.stage = 0
				if next := skipJSXTrivia(source, i); next < len(source) && (source[next] == '"' || source[next] == '\'') {
					moduleDeclaration.stage = 'n'
				}
			} else if moduleDeclaration.stage == 'e' && (token.text == "with" || token.text == "assert") &&
				moduleDeclaration.braceDepth == len(braces) && moduleDeclaration.parenDepth == len(parens) &&
				moduleDeclaration.bracketDepth == bracketDepth {
				moduleDeclaration.stage = 'a'
			}
			if statementExpected {
				switch token.text {
				case "return", "debugger":
					restrictedStatement = 1
				case "break", "continue":
					restrictedStatement = 2
				}
			}
			switch token.text {
			case "if", "while", "for", "with", "switch", "catch":
				token.control = statementExpected
			}
			if token.text == "function" {
				pendingFunction = true
				functionGenerator = false
				functionAsync = len(tokens) > 0 && tokens[len(tokens)-1].text == "async" && !token.lineBefore
				functionDeclaration = statementExpected
				functionAngleDepth = typeAngles
			}
			if token.text == "class" {
				instantiationInvalid++
				if n := len(decorators); n > 0 && decorators[n-1].evidenceConditional == (evidenceConditional{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth}) {
					statementExpected = decorators[n-1].declaration
					decorators = decorators[:n-1]
				}
				classes = append(classes, evidenceClass{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth, declaration: statementExpected, classBody: true, angleDepth: typeAngles})
			}
			if mode.typescript && (token.text == "interface" || token.text == "enum" || token.text == "namespace" || token.text == "module" ||
				token.text == "global" && len(tokens) > 0 && tokens[len(tokens)-1].text == "declare") &&
				(statementExpected || len(tokens) > 0 && (tokens[len(tokens)-1].text == "declare" || tokens[len(tokens)-1].text == "const")) &&
				evidenceDeclarationHead(source, i, token.text) {
				classes = append(classes, evidenceClass{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth, declaration: true, angleDepth: typeAngles, typeSyntax: token.text == "interface"})
			}
			if mode.typescript && (token.text == "as" || token.text == "satisfies") && !canStartRegexp {
				remapping := token.text == "as" && len(braces) > 0 && bracketDepth > 0 &&
					braces[len(braces)-1].mappedKeyDepth == bracketDepth && braces[len(braces)-1].parenDepth == len(parens)
				if len(tokens) > 0 && evidenceCompletedType(tokens[len(tokens)-1]) && !remapping {
					instantiationInvalid++
				}
				// A generic type after an assertion completes the existing
				// expression; its final '>' does not introduce a regexp operand.
				typeAssertion = true
				assertionAngles = 0
				assertionBoundary = evidenceTypeAlias{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth, angleDepth: typeAngles}
			}
			if token.text == "instanceof" {
				instantiationInvalid++
			}
			if token.text == "instanceof" || token.text == "in" {
				typeAssertion = false
			}
			if token.text == "in" && len(braces) > 0 {
				brace := &braces[len(braces)-1]
				if brace.methodHead && bracketDepth == brace.bracketDepth+1 && len(parens) == brace.parenDepth {
					brace.mappedKeyDepth = bracketDepth
				}
			}
			switch token.text {
			case "return", "throw", "case", "default", "delete", "void", "typeof", "new", "in", "instanceof", "else", "do":
				canStartRegexp = true
			case "await":
				canStartRegexp = evidenceCurrentMode(mode, braces, parens, arrows).scope.async
			case "of":
				usingBinding := false
				if len(tokens) > 0 && tokens[len(tokens)-1].text == "using" && !token.lineBefore {
					// `using` can itself be the iteration variable. It starts
					// a declaration here only if another `of` follows its binding.
					if next := skipJSXTrivia(source, i); next < len(source) {
						name, _, valid := evidenceIdentifier(source, next)
						usingBinding = valid && name == "of"
					}
				}
				canStartRegexp = !canStartRegexp && len(parens) > 0 && parens[len(parens)-1].forLoop &&
					len(tokens) > 0 && tokens[len(tokens)-1].text != "const" && tokens[len(tokens)-1].text != "let" && tokens[len(tokens)-1].text != "var" && !usingBinding
			case "yield":
				canStartRegexp = evidenceCurrentMode(mode, braces, parens, arrows).scope.generator
				if canStartRegexp {
					restrictedStatement = 1 // yield cannot take an operand across a newline
				}
			case "extends":
				canStartRegexp = len(classes) > 0 && classes[len(classes)-1].braceDepth == len(braces) && classes[len(classes)-1].parenDepth == len(parens) && classes[len(classes)-1].bracketDepth == bracketDepth
			default:
				canStartRegexp = false
			}
			if mode.typescript {
				inType := argumentType || typeAssertion || prefixAssertionDepth > 0 || typeAlias.stage == 't' || variable.stage == 't' ||
					len(parens) > 0 && (parens[len(parens)-1].typeSyntax || parens[len(parens)-1].parameterType)
				if n := len(functionBodies); n > 0 && functionBodies[n-1].returnType {
					inType = true
				}
				if n := len(braces); n > 0 {
					brace := braces[n-1]
					inType = inType || brace.typeSyntax || brace.fieldType && brace.parenDepth == len(parens) && brace.bracketDepth == bracketDepth
				}
				if inType {
					// Type keywords are not their runtime unary operators:
					// void is complete, while typeof/keyof need a type operand.
					canStartRegexp = token.text == "typeof" || token.text == "keyof" || token.text == "readonly" || token.text == "infer" || token.text == "unique" || token.text == "new" || token.text == "abstract" || token.text == "asserts" || token.text == "extends" || token.text == "is" || token.text == "as" || token.text == "satisfies"
				}
			}
			switch token.text {
			case "else", "do", "try", "finally", "catch":
				statementExpected = true
			case "export", "async":
				// These may prefix a function declaration at statement level.
			case "default":
				declaration := false
				if statementExpected && len(tokens) > 0 && tokens[len(tokens)-1].text == "export" {
					next := skipJSXTrivia(source, i)
					declaration = next < len(source) && source[next] == '@'
					name, end, valid := evidenceIdentifier(source, next)
					if valid {
						declaration = name == "function" || name == "class" || mode.typescript && name == "interface"
						if name == "async" || mode.typescript && name == "abstract" {
							next = skipJSXTrivia(source, end)
							following, _, valid := evidenceIdentifier(source, next)
							declaration = valid && (name == "async" && following == "function" &&
								!strings.ContainsAny(source[end:next], "\r\n\u2028\u2029") ||
								name == "abstract" && following == "class")
						}
					}
				}
				statementExpected = declaration
			case "declare", "abstract":
				statementExpected = mode.typescript && statementExpected
			default:
				statementExpected = false
			}
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(source) && source[i+1] >= '0' && source[i+1] <= '9':
			i = scanEvidenceNumber(source, i)
			token.kind = 'n'
			markEvidenceMember(braces, len(parens), bracketDepth, typeAngles, tokens, &token, canStartRegexp)
			canStartRegexp = false
			statementExpected = false
		default:
			i++
			if stopAtBrace && c == '}' && len(braces) == 0 {
				return accumulated, i, true
			}
			token.text = source[start:i]
			if token.text == "." && i+1 < len(source) && source[i] == '.' && source[i+1] == '.' {
				i += 2
				token.text = source[start:i]
			} else if i < len(source) && (token.text == "+" && source[i] == '+' || token.text == "-" && source[i] == '-' || token.text == "?" && (source[i] == '.' && !(i+1 < len(source) && source[i+1] >= '0' && source[i+1] <= '9') || source[i] == '?') || token.text == "=" && source[i] == '>' || token.text == "&" && source[i] == '&' || token.text == "|" && source[i] == '|' || token.text == "<" && (source[i] == '=' || source[i] == '<')) {
				i++
				token.text = source[start:i]
			}
			if mode.typescript && typeSyntax && token.text == "<<" {
				// Erased nested angles are separate delimiters, not a shift.
				// Visit the second opener normally so both participate in
				// the type scope and the eventual operand resumption.
				token.text = "<"
				i--
			}
			arrowEnd := len(arrows)
			for len(arrows) > 0 {
				top := arrows[len(arrows)-1]
				if !(token.text == ")" && top.parenDepth >= len(parens) ||
					token.text == "]" && top.bracketDepth >= bracketDepth ||
					token.text == "}" && top.braceDepth >= len(braces) ||
					(token.text == ";" || token.text == ",") && top.braceDepth == len(braces) &&
						top.parenDepth == len(parens) && top.bracketDepth == bracketDepth && top.angleDepth == typeAngles) {
					break
				}
				arrows = arrows[:len(arrows)-1]
			}
			if token.text == "," && len(arrows) < arrowEnd && len(instantiations) > 0 {
				top := &instantiations[len(instantiations)-1]
				end := min(arrowEnd, top.arrowDepth)
				if top.invalid == instantiationInvalid && top.arrows == nil && end > len(arrows) &&
					top.braceDepth == len(braces) && top.parenDepth == len(parens) && top.bracketDepth == bracketDepth {
					// Until the closing angle decides whether this comma is erased,
					// use the enclosing scope, but retain the arrow stack to restore.
					top.arrows = arrows[:end:end]
					arrows = arrows[:len(arrows):len(arrows)]
				}
			}
			if n := len(classes); n > 0 && classes[n-1].braceDepth == len(braces) && classes[n-1].parenDepth == len(parens) && classes[n-1].bracketDepth == bracketDepth && classes[n-1].angleDepth == typeAngles {
				if token.text == ":" || token.text == "=" || token.text == "(" && len(tokens) > 0 && tokens[len(tokens)-1].text == "class" {
					classes = classes[:n-1] // property named class, not a class body
				}
			}
			if typeAssertion && assertionAngles == 0 && assertionBoundary.braceDepth == len(braces) &&
				assertionBoundary.parenDepth == len(parens) && assertionBoundary.bracketDepth == bracketDepth {
				continues := false
				switch token.text {
				case "<", ".", "&", "|", "[", "?", ":":
					continues = true
				case "(", "{":
					continues = canStartRegexp
				case "=>":
					continues = len(tokens) > 0 && tokens[len(tokens)-1].typeParameters
				}
				if !continues {
					typeAssertion = false
					typeSyntax = false
				}
			}
			memberLevel := len(braces) > 0 && (!braces[len(braces)-1].statement || braces[len(braces)-1].classBody) &&
				braces[len(braces)-1].parenDepth == len(parens) && braces[len(braces)-1].bracketDepth == bracketDepth &&
				braces[len(braces)-1].angleDepth == typeAngles
			if memberLevel {
				brace := &braces[len(braces)-1]
				switch token.text {
				case ":":
					brace.fieldType = mode.typescript && brace.classBody && !bodyPending && !brace.initialized
					brace.memberHead = false
					brace.methodHead = false
				case "=":
					brace.fieldType = false
					brace.initialized = true
					brace.memberHead = false
					brace.methodHead = false
				case ",", ";":
					brace.memberHead = true
					brace.methodHead = false
					brace.fieldType = false
					brace.initialized = false
					brace.methodGenerator = false
					brace.methodAsync = false
				case "*":
					if brace.decorator && !canStartRegexp {
						// At member depth a completed decorator is followed by
						// a generator star, not a multiplication expression.
						brace.decorator = false
						brace.memberHead = true
					}
					if brace.memberHead {
						brace.methodGenerator = true
						brace.methodAsync = brace.methodHead && len(tokens) > 0 && tokens[len(tokens)-1].property && tokens[len(tokens)-1].text == "async" && !token.lineBefore
					}
				case "#":
					markEvidenceMember(braces, len(parens), bracketDepth, typeAngles, tokens, &token, canStartRegexp)
				case "...":
					brace.memberHead = false
					brace.methodHead = false
				case "[":
					if brace.decorator && !canStartRegexp {
						brace.decorator = false
						brace.memberHead = true
					}
					if brace.classBody && token.lineBefore && !brace.initialized && !canStartRegexp {
						brace.memberHead = true
						brace.fieldType = false
					}
					brace.methodHead = brace.memberHead
					brace.methodAsync = brace.methodHead && (brace.methodAsync ||
						len(tokens) > 0 && tokens[len(tokens)-1].property && tokens[len(tokens)-1].text == "async" && !token.lineBefore)
					brace.memberHead = false
				}
			}
			if token.text == "=" && moduleDeclaration.stage == 'n' &&
				moduleDeclaration.braceDepth == len(braces) && moduleDeclaration.parenDepth == len(parens) &&
				moduleDeclaration.bracketDepth == bracketDepth {
				moduleDeclaration.stage = 0 // TypeScript import-equals is an expression initializer
			}
			if variable.stage != 0 && variable.braceDepth == len(braces) && variable.parenDepth == len(parens) &&
				variable.bracketDepth == bracketDepth && variable.angleDepth == typeAngles {
				switch token.text {
				case "{", "[":
					if variable.stage == 'n' {
						variable.stage = 'p'
					}
				case ":":
					if variable.stage == 'b' {
						variable.stage = 't'
					}
				case "=":
					variable.stage = 'i'
				case ",":
					variable.stage = 'n'
				case ";":
					variable.stage = 0
				}
			}
			for len(instantiations) > 0 {
				top := instantiations[len(instantiations)-1]
				closing := token.text == ")" && top.parenDepth >= len(parens) ||
					token.text == "]" && top.bracketDepth >= bracketDepth ||
					token.text == "}" && top.braceDepth >= len(braces) ||
					token.text == ";" && top.braceDepth == len(braces) && top.parenDepth == len(parens) && top.bracketDepth == bracketDepth
				if !closing {
					break
				}
				instantiations = instantiations[:len(instantiations)-1]
			}
			// Optional type members have no runtime ':'; never let unmatched
			// punctuation in a closed scope affect a later label or object.
			for len(conditionals) > 0 {
				top := conditionals[len(conditionals)-1]
				if !(token.text == ")" && top.parenDepth >= len(parens) ||
					token.text == "]" && top.bracketDepth >= bracketDepth ||
					token.text == "}" && top.braceDepth >= len(braces)) {
					break
				}
				conditionals = conditionals[:len(conditionals)-1]
			}
			if token.text == "*" && pendingFunction {
				functionGenerator = true
			}
			switch token.text {
			case "*", "/", "%", "^", "~", "<=", "&&", "||", "??", "!", "++", "--":
				instantiationInvalid++
			case ".", "[":
				if n := len(tokens); n > 0 && tokens[n-1].kind == 'i' &&
					(n < 2 || tokens[n-2].text != "." && tokens[n-2].text != "?.") &&
					(tokens[n-1].text == "import" && token.text == "." ||
						tokens[n-1].text == "super" && (n < 2 || tokens[n-2].text != "typeof")) {
					instantiationInvalid++
				}
			case "#":
				if evidenceRuntimePrivateAccess(tokens) {
					instantiationInvalid++
				}
			case ";", "=", "+", "-":
				if n := len(instantiations); n > 0 {
					negativeType := token.text == "-" && token.operand
					if token.text == "-" && !negativeType && evidenceNegativeTypeHead(tokens, len(tokens)) {
						next := skipJSXTrivia(source, i)
						negativeType = next < len(source) && source[next] >= '0' && source[next] <= '9'
					}
					top := instantiations[n-1]
					// A direct '=' in an async generic head supplies a type
					// default. It cannot assign to the preceding comparison;
					// other runtime operators still invalidate the candidate.
					genericDefault := token.text == "=" && top.async
					if top.braceDepth == len(braces) && top.parenDepth == len(parens) && top.bracketDepth == bracketDepth && !negativeType && !genericDefault {
						instantiationInvalid++
					}
				}
			}
			if typeAlias.stage != 0 && typeAlias.braceDepth == len(braces) && typeAlias.parenDepth == len(parens) &&
				typeAlias.bracketDepth == bracketDepth && typeAlias.angleDepth == typeAngles {
				if token.text == "=" && typeAlias.stage == '=' {
					typeAlias.stage = 't'
				} else if token.text == ";" || typeAlias.stage == 'n' {
					typeAlias.stage = 0
				}
			}
			switch token.text {
			case "@":
				if memberLevel {
					brace := &braces[len(braces)-1]
					brace.memberHead = false
					brace.methodHead = false
					brace.decorator = true
				}
				if !memberLevel {
					depths := evidenceConditional{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth}
					if n := len(decorators); n == 0 || decorators[n-1].evidenceConditional != depths {
						statementLevel := len(parens) == 0 && bracketDepth == 0
						if len(braces) > 0 {
							brace := braces[len(braces)-1]
							statementLevel = brace.statement && len(parens) == brace.parenDepth && bracketDepth == brace.bracketDepth
						}
						declaration := statementExpected || token.lineBefore && !canStartRegexp && statementLevel
						decorators = append(decorators, evidenceDecorator{evidenceConditional: depths, declaration: declaration})
					}
				}
				canStartRegexp = true
				statementExpected = false
			case "(":
				functionParameters := pendingFunction && functionAngleDepth == typeAngles
				paren := evidenceParen{functionBody: functionParameters, declaration: functionDeclaration, generator: functionGenerator, async: functionAsync, typeSyntax: typeSyntax}
				paren.braceDepth = len(braces)
				paren.bracketDepth = bracketDepth
				paren.angleDepth = typeAngles
				if mode.typescript {
					paren.typeParameterHead = 'n'
				}
				if !paren.functionBody {
					paren.async = len(tokens) > 0 && !token.lineBefore &&
						(tokens[len(tokens)-1].text == "async" || tokens[len(tokens)-1].text == ">" && tokens[len(tokens)-1].async)
				}
				if memberLevel && braces[len(braces)-1].methodHead {
					paren.functionBody = !typeSyntax
					paren.declaration = braces[len(braces)-1].classBody
					paren.generator = braces[len(braces)-1].methodGenerator
					paren.async = braces[len(braces)-1].methodAsync
					braces[len(braces)-1].methodGenerator = false
					braces[len(braces)-1].methodAsync = false
					braces[len(braces)-1].memberHead = false
					braces[len(braces)-1].methodHead = false
				}
				if functionParameters {
					pendingFunction = false
				}
				paren.scopeIndex = -1
				if n := len(parens); n > 0 {
					paren.scopeIndex = parens[n-1].scopeIndex
				}
				if paren.functionBody {
					scopeOrder++
					paren.scopeOrder = scopeOrder
					paren.scopeIndex = len(parens)
				}
				if len(tokens) > 0 {
					paren.control = tokens[len(tokens)-1].control
					paren.forLoop = paren.control && tokens[len(tokens)-1].text == "for"
					if tokens[len(tokens)-1].text == "await" && len(tokens) > 1 && tokens[len(tokens)-2].text == "for" {
						paren.control = tokens[len(tokens)-2].control
						paren.forLoop = paren.control
					}
				}
				parens = append(parens, paren)
				canStartRegexp = true
				statementExpected = false
			case ")":
				canStartRegexp = false
				statementExpected = false
				if n := len(parens); n > 0 {
					paren := parens[n-1]
					token.typeParameters = paren.typeSyntax && paren.typeParameterHead != 0
					parens = parens[:n-1]
					token.async = paren.async
					canStartRegexp = paren.control
					statementExpected = paren.control
					next := skipJSXTrivia(source, i)
					arrowHead := !paren.typeSyntax && !paren.control && next < len(source) &&
						(strings.HasPrefix(source[next:], "=>") || mode.typescript && source[next] == ':' &&
							!(len(conditionals) > 0 && conditionals[len(conditionals)-1].evidenceConditional == (evidenceConditional{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth})))
					if paren.functionBody || arrowHead {
						functionBodies = append(functionBodies, evidenceFunctionBody{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth, angleDepth: typeAngles, declaration: paren.declaration, generator: paren.generator && paren.functionBody, async: paren.async, arrow: !paren.functionBody})
					}
				}
			case "{":
				// A bare block cannot continue an expression statement across
				// a newline. Object literals in operands and arrow bodies still
				// retain their expression context.
				statementLevel := len(parens) == 0 && bracketDepth == 0
				if n := len(braces); n > 0 {
					b := braces[n-1]
					statementLevel = b.statement && b.parenDepth == len(parens) && b.bracketDepth == bracketDepth
				}
				if token.lineBefore && !canStartRegexp && statementLevel && !bodyPending {
					statementExpected = true
					for len(arrows) > 0 {
						a := arrows[len(arrows)-1]
						if a.braceDepth != len(braces) || a.parenDepth != len(parens) || a.bracketDepth != bracketDepth {
							break
						}
						arrows = arrows[:len(arrows)-1]
					}
				}
				brace := evidenceBrace{statement: statementExpected, regexpAfter: statementExpected, typeSyntax: typeSyntax}
				typeLiteral := bodyPending && functionBodies[bodyIndex].returnType && canStartRegexp
				functionBody := bodyPending && !typeLiteral
				if functionBody {
					brace = evidenceBrace{statement: true, regexpAfter: functionBodies[bodyIndex].declaration, functionBody: true, generator: functionBodies[bodyIndex].generator, async: functionBodies[bodyIndex].async}
					functionBodies = functionBodies[:bodyIndex]
				} else if typeLiteral {
					brace = evidenceBrace{typeSyntax: true}
				} else if !statementExpected && len(tokens) > 0 && (!tokens[len(tokens)-1].typeArrow && tokens[len(tokens)-1].text == "=>" || tokens[len(tokens)-1].text == ")") {
					// Arrow functions and object methods contain statements, but
					// closing their bodies does not end a statement declaration.
					brace = evidenceBrace{statement: true, functionBody: true, async: tokens[len(tokens)-1].async}
				} else if len(braces) > 0 && braces[len(braces)-1].classBody && len(tokens) > 0 && tokens[len(tokens)-1].text == "static" {
					// A class static initialization block contains statements,
					// unlike an object-valued field initializer.
					brace = evidenceBrace{statement: true, regexpAfter: true}
				}
				if n := len(classes); n > 0 && !functionBody && classes[n-1].braceDepth == len(braces) && classes[n-1].parenDepth == len(parens) && classes[n-1].bracketDepth == bracketDepth && classes[n-1].angleDepth == typeAngles {
					brace = evidenceBrace{statement: !classes[n-1].typeSyntax, regexpAfter: classes[n-1].declaration, classBody: classes[n-1].classBody, typeSyntax: classes[n-1].typeSyntax}
					classes = classes[:n-1]
				}
				brace.scopeIndex = -1
				if n := len(braces); n > 0 {
					brace.scopeIndex = braces[n-1].scopeIndex
				}
				if brace.functionBody {
					scopeOrder++
					brace.scopeOrder = scopeOrder
					brace.scopeIndex = len(braces)
				}
				token.functionBody = functionBody
				// Runtime bodies share the type cache's delimiter stack, but
				// only erased containers may acquire newline member names.
				token.typeLiteral = brace.typeSyntax && !brace.statement
				if !brace.statement && !brace.classBody && !token.typeLiteral && len(instantiations) > 0 {
					top := instantiations[len(instantiations)-1]
					token.typeLiteral = top.invalid == instantiationInvalid
				}
				if functionBody {
					instantiationInvalid++
				}
				brace.parenDepth = len(parens)
				brace.bracketDepth = bracketDepth
				brace.angleDepth = typeAngles
				brace.memberHead = !brace.statement || brace.classBody
				braces = append(braces, brace)
				canStartRegexp = true
				statementExpected = brace.statement
			case "}":
				canStartRegexp = true
				if n := len(braces); n > 0 {
					canStartRegexp = braces[n-1].regexpAfter
					if n > 1 && braces[n-1].statement && braces[n-2].classBody && !braces[n-2].initialized {
						braces[n-2].memberHead = true
						braces[n-2].fieldType = false
						braces[n-2].initialized = false
					}
					braces = braces[:n-1]
				}
				if moduleDeclaration.stage == 'a' && moduleDeclaration.braceDepth == len(braces) &&
					moduleDeclaration.parenDepth == len(parens) && moduleDeclaration.bracketDepth == bracketDepth {
					moduleDeclaration.stage = 'e'
				} else if moduleDeclaration.stage == 'x' && moduleDeclaration.braceDepth == len(braces) &&
					moduleDeclaration.parenDepth == len(parens) && moduleDeclaration.bracketDepth == bracketDepth {
					moduleDeclaration.stage = 'f'
				}
				statementExpected = canStartRegexp
			case "<":
				classHeader := len(classes) > 0 && classes[len(classes)-1].braceDepth == len(braces) && classes[len(classes)-1].parenDepth == len(parens) && classes[len(classes)-1].bracketDepth == bracketDepth
				methodHeader := memberLevel && braces[len(braces)-1].methodHead
				fieldType := memberLevel && braces[len(braces)-1].fieldType
				if mode.typescript && !canStartRegexp && !typeSyntax && !genericArrow && !pendingFunction && !bodyPending && !classHeader && !methodHeader && !fieldType && typeAlias.stage == 0 && variable.stage != 't' {
					instantiations = append(instantiations, evidenceInstantiation{evidenceConditional: evidenceConditional{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth}, invalid: instantiationInvalid, async: len(tokens) > 0 && tokens[len(tokens)-1].text == "async" && !token.lineBefore, arrowDepth: len(arrows)})
				}
				if mode.typescript && (typeSyntax || genericArrow || pendingFunction || bodyPending || classHeader || methodHeader || fieldType || typeAlias.stage != 0 || variable.stage == 't') {
					typeAngles++
					if genericArrow {
						// Type-parameter commas/defaults belong to the head,
						// not to the containing variable declaration.
						genericArrowDepth = typeAngles
						genericArrowAsync = asyncHead
					}
				}
				if typeAssertion {
					if assertionAngles == 0 {
						assertionParameters = token.operand
					}
					assertionAngles++
				}
				canStartRegexp = true
				statementExpected = false
			case ">":
				canStartRegexp = true
				if typeAngles > 0 {
					if typeAngles == genericArrowDepth {
						token.async = genericArrowAsync
						genericArrowDepth = 0
						genericArrowAsync = false
					}
					typeAngles--
					canStartRegexp = false
				} else if n := len(instantiations); n > 0 {
					top := instantiations[n-1]
					if top.braceDepth == len(braces) && top.parenDepth == len(parens) && top.bracketDepth == bracketDepth {
						canStartRegexp = top.invalid != instantiationInvalid
						token.async = top.async && top.invalid == instantiationInvalid
						instantiations = instantiations[:n-1]
						if top.arrows != nil && top.invalid == instantiationInvalid {
							next := skipJSXTrivia(source, i)
							if next < len(source) && source[next] == '>' && n > 1 {
								parent := &instantiations[n-2]
								if parent.invalid == instantiationInvalid && parent.arrows == nil && parent.arrowDepth > len(arrows) &&
									parent.braceDepth == len(braces) && parent.parenDepth == len(parens) && parent.bracketDepth == bracketDepth {
									end := min(len(top.arrows), parent.arrowDepth)
									parent.arrows = top.arrows[:end:end]
								}
							} else if evidenceInstantiationContinuesSource(source, next) {
								arrows = top.arrows
							}
						}
					}
				}
				if assertionAngles > 0 {
					assertionAngles--
					canStartRegexp = assertionAngles == 0 && assertionParameters
				}
				if prefixAssertionDepth > 0 && typeAngles < prefixAssertionDepth {
					prefixAssertionDepth = 0
					canStartRegexp = true
				}
				statementExpected = false
			case ";":
				moduleDeclaration.stage = 0
				if bodyPending {
					functionBodies = functionBodies[:bodyIndex]
				}
				canStartRegexp = true
				statementExpected = len(parens) == 0 || len(braces) > 0 && braces[len(braces)-1].statement && len(parens) == braces[len(braces)-1].parenDepth
			case "[":
				bracketDepth++
				canStartRegexp = true
				statementExpected = false
			case "?":
				if !(mode.typescript && memberLevel && braces[len(braces)-1].methodHead) {
					conditionals = append(conditionals, evidenceTernary{evidenceConditional: evidenceConditional{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth}, arrowDepth: len(arrows)})
				}
				canStartRegexp = true
				statementExpected = false
			case ":":
				if bodyPending {
					functionBodies[bodyIndex].returnType = true
				}
				canStartRegexp = true
				conditional := len(conditionals) > 0 && conditionals[len(conditionals)-1].evidenceConditional == (evidenceConditional{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth})
				if conditional {
					arrows = arrows[:min(len(arrows), conditionals[len(conditionals)-1].arrowDepth)]
					conditionals = conditionals[:len(conditionals)-1]
				} else if !bodyPending && (len(braces) == 0 || braces[len(braces)-1].statement) {
					// A case-label colon ends its expression, including any
					// concise arrows. Ternaries retain their owning arrow;
					// return annotations and nested object/type members do not
					// end the surrounding runtime expression.
					for len(arrows) > 0 {
						top := arrows[len(arrows)-1]
						if top.braceDepth != len(braces) || top.parenDepth != len(parens) || top.bracketDepth != bracketDepth || top.angleDepth != typeAngles {
							break
						}
						arrows = arrows[:len(arrows)-1]
					}
				}
				statementExpected = !conditional && (len(braces) == 0 || braces[len(braces)-1].statement)
			case "]":
				if bracketDepth > 0 {
					bracketDepth--
				}
				if n := len(braces); n > 0 {
					b := braces[n-1]
					if b.mappedKeyDepth > bracketDepth {
						braces[n-1].mappedKeyDepth = 0
					}
					token.property = b.methodHead && b.parenDepth == len(parens) && b.bracketDepth == bracketDepth && b.angleDepth == typeAngles
				}
				canStartRegexp = false
				statementExpected = false
			case "!":
				// TypeScript's postfix non-null assertion leaves an expression
				// complete; prefix logical negation still expects an operand.
				canStartRegexp = !(mode.typescript && !canStartRegexp && !token.lineBefore)
				statementExpected = false
			case "=>":
				token.async = len(tokens) > 0 && tokens[len(tokens)-1].async ||
					len(tokens) > 1 && tokens[len(tokens)-1].kind == 'i' && tokens[len(tokens)-2].text == "async" && !tokens[len(tokens)-1].lineBefore
				if bodyPending && functionBodies[bodyIndex].arrow && !canStartRegexp &&
					!(len(tokens) > 0 && tokens[len(tokens)-1].typeParameters) {
					token.async = functionBodies[bodyIndex].async
					functionBodies = functionBodies[:bodyIndex]
					typeSyntax = false // the implementation arrow ends its return annotation
				}
				token.typeArrow = typeSyntax
				if !typeSyntax && (token.async || len(tokens) > 0 && tokens[len(tokens)-1].kind == 'i') {
					instantiationInvalid++
				}
				if next := skipJSXTrivia(source, i); !typeSyntax && next < len(source) && source[next] != '{' {
					scopeOrder++
					arrows = append(arrows, evidenceArrow{evidenceConditional: evidenceConditional{braceDepth: len(braces), parenDepth: len(parens), bracketDepth: bracketDepth}, angleDepth: typeAngles, async: token.async, scopeOrder: scopeOrder})
				}
				canStartRegexp = true
				statementExpected = false
			case "++", "--":
				// Prefix updates still need an operand. A newline also rules
				// out a postfix update of the preceding expression.
				canStartRegexp = token.operand || token.lineBefore
				statementExpected = false
			case ".", "?.":
				canStartRegexp = false
				statementExpected = false
			default:
				canStartRegexp = true
				statementExpected = false
			}
		}
		if parameterLevel && parameterIndex < len(parens) {
			markEvidenceTypeParameter(&parens[parameterIndex], token)
		}
		if variable.stage == 'p' && (token.text == "}" || token.text == "]") &&
			variable.braceDepth == len(braces) && variable.parenDepth == len(parens) &&
			variable.bracketDepth == bracketDepth && variable.angleDepth == typeAngles {
			variable.stage = 'b'
		}
		if mode.typescript && token.kind == 'p' && token.text == "<<" {
			// The lexical goal still treats a shift as an operand boundary,
			// but TypeScript can reinterpret its two angles as nested generic
			// openers (for example a generic function type argument).
			token.text = "<"
			token.shift = true
			appendToken(token)
			token.lineBefore = false
			token.operand = true
			token.shift = false
		}
		appendToken(token)
	}
	return accumulated, len(source), false
}

// Consume one numeric literal, leaving its member-access dot as punctuation.
// Decimal dots are permitted once; radix literals and bigint suffixes never
// consume dots. Exponent signs belong to the number, not a binary operator.
func scanEvidenceNumber(source string, i int) int {
	if source[i] == '0' && i+1 < len(source) && strings.ContainsRune("xXoObB", rune(source[i+1])) {
		i += 2
		for i < len(source) && (source[i] >= '0' && source[i] <= '9' || source[i] >= 'a' && source[i] <= 'f' || source[i] >= 'A' && source[i] <= 'F' || source[i] == '_') {
			i++
		}
	} else {
		for i < len(source) && (source[i] >= '0' && source[i] <= '9' || source[i] == '_') {
			i++
		}
		if i < len(source) && source[i] == '.' {
			i++
			for i < len(source) && (source[i] >= '0' && source[i] <= '9' || source[i] == '_') {
				i++
			}
		}
		if i < len(source) && (source[i] == 'e' || source[i] == 'E') {
			i++
			if i < len(source) && (source[i] == '+' || source[i] == '-') {
				i++
			}
			for i < len(source) && (source[i] >= '0' && source[i] <= '9' || source[i] == '_') {
				i++
			}
		}
	}
	if i < len(source) && source[i] == 'n' {
		i++
	}
	return i
}

// In TSX a comma, default, or a real constraint after the first type parameter
// disambiguates a generic arrow from JSX. Make that decision at the opening
// syntax, not by searching ahead for a closing tag that may occur in a string.
func evidenceGenericArrow(source string) bool {
	name, i, valid := evidenceIdentifier(source, skipJSXTrivia(source, 1))
	if !valid || name == "" {
		return false
	}
	if name == "const" {
		name, i, valid = evidenceIdentifier(source, skipJSXTrivia(source, i))
		if !valid || name == "" {
			return false
		}
	}
	i = skipJSXTrivia(source, i)
	if i < len(source) && source[i] == ',' {
		return true
	}
	if i < len(source) && source[i] == '=' && (i+1 == len(source) || source[i+1] != '=' && source[i+1] != '>') {
		return true
	}
	constraint, end, valid := evidenceIdentifier(source, i)
	if !valid || constraint != "extends" {
		return false
	}
	end = skipJSXTrivia(source, end)
	return end < len(source) && source[end] != '=' && source[end] != '>' && source[end] != '/'
}

// Within candidate type arguments, a full generic function head establishes an
// erased context even in TSX. Reuse type-argument and literal balancing rather
// than interpreting a later quoted closing tag as JSX.
func evidenceGenericFunctionType(source string) bool {
	end, ok := scanJSXTypeArguments(source, 0)
	if !ok {
		return false
	}
	i := skipJSXTrivia(source, end)
	if i >= len(source) || source[i] != '(' {
		return false
	}
	depth := 1
	for i++; i < len(source); i++ {
		i = skipJSXTrivia(source, i)
		if i >= len(source) {
			break
		}
		switch source[i] {
		case '\'', '"':
			i = skipEvidenceQuote(source, i) - 1
		case '`':
			_, end, closed := scanEvidenceTemplate(source, i, evidenceMode{typescript: true}, nil)
			if !closed {
				return false
			}
			i = end - 1
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return strings.HasPrefix(source[skipJSXTrivia(source, i+1):], "=>")
			}
		}
	}
	return false
}

// Recognize a complete JSX element or fragment before treating any text as
// opaque. In particular, an opening <T> alone may be TypeScript type syntax.
// Only expression-container tokens escape this recognizer; tag names, text,
// and quoted attributes cannot become module-loading evidence.
func scanJSXEvidence(source string, mode evidenceMode, accumulated []evidenceToken) (tokens []evidenceToken, consumed int, ok bool) {
	tokens = accumulated
	key := evidenceJSXFailure{remaining: len(source), async: mode.scope.async, generator: mode.scope.generator}
	if _, failed := mode.jsxFailures[key]; failed {
		return accumulated, 0, false
	}
	defer func() {
		if !ok {
			tokens = accumulated // discard all tentative descendant expressions
			mode.jsxFailures[key] = struct{}{}
		}
	}()
	i := skipJSXTrivia(source, 1) // opening <
	name, end := scanJSXName(source, i)
	i = end
	if name != "" {
		i = skipJSXTrivia(source, i)
	}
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
	expression := func() bool {
		// Preserve container nesting just as for template interpolation, so
		// comma expressions do not become extra import() arguments.
		tokens = append(tokens, evidenceToken{kind: 'p', text: "{"})
		var consumed int
		var closed bool
		tokens, consumed, closed = scanModuleEvidence(source[i+1:], mode, true, tokens)
		if !closed {
			return false
		}
		tokens = append(tokens, evidenceToken{kind: 'p', text: "}"})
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
			if source[i] == '/' {
				end := skipJSXTrivia(source, i+1)
				if end < len(source) && source[end] == '>' {
					return tokens, end + 1, true
				}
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
			closingStart := skipJSXTrivia(source, i+1)
			if closingStart < len(source) && source[closingStart] == '/' {
				closing, end := scanJSXName(source, skipJSXTrivia(source, closingStart+1))
				if closing != name {
					return nil, 0, false
				}
				end = skipJSXTrivia(source, end)
				if end < len(source) && source[end] == '>' {
					return tokens, end + 1, true
				}
				return nil, 0, false
			}
			nested, consumed, ok := scanJSXEvidence(source[i:], mode, tokens)
			if !ok {
				return nil, 0, false
			}
			tokens = nested // share one accumulator through all enclosing elements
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
			_, end, closed := scanEvidenceTemplate(source, i, evidenceMode{typescript: true}, nil)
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
	segment := func(at int) int {
		if at >= len(source) || evidenceWhitespace(source[at:]) > 0 || !identifierStart(source[at]) {
			return at
		}
		at++
		for at < len(source) && evidenceWhitespace(source[at:]) == 0 && (identifierPart(source[at]) || source[at] == '-' || source[at] == ':') {
			at++
		}
		return at
	}
	i = segment(i)
	if i == start {
		return "", i
	}
	var normalized strings.Builder
	for {
		dot := skipJSXTrivia(source, i)
		if dot >= len(source) || source[dot] != '.' {
			break
		}
		next := skipJSXTrivia(source, dot+1)
		end := segment(next)
		if end == next {
			break
		}
		if normalized.Len() == 0 && (dot != i || next != dot+1) {
			normalized.WriteString(source[start:i])
		}
		if normalized.Len() > 0 {
			normalized.WriteByte('.')
			normalized.WriteString(source[next:end])
		}
		i = end
	}
	if normalized.Len() > 0 {
		return normalized.String(), i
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
func scanEvidenceTemplate(source string, i int, mode evidenceMode, tokens []evidenceToken) ([]evidenceToken, int, bool) {
	open := len(tokens)
	tokens = append(tokens, evidenceToken{kind: 't'})
	for i++; i < len(source); {
		switch source[i] {
		case '\\':
			i++
			if i < len(source) {
				i++
			}
		case '`':
			tokens[open].template = len(tokens) - open + 1
			return tokens, i + 1, true
		case '$':
			if i+1 < len(source) && source[i+1] == '{' {
				// Keep interpolation punctuation nested for import() options,
				// while retaining executable references within the expression.
				tokens = append(tokens, evidenceToken{kind: 'p', text: "{", interpolation: true})
				var consumed int
				var closed bool
				tokens, consumed, closed = scanModuleEvidence(source[i+2:], mode, true, tokens)
				tokens = append(tokens, evidenceToken{kind: 'p', text: "}"}, evidenceToken{kind: 'b'})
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
			// Bun accepts these module-specifier escapes even with ESM syntax
			// or a strict directive, so do not infer stricter mode restrictions.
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
	return value.String(), 's'
}
