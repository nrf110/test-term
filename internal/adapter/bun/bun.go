// Package bun adapts Bun's native test runner with static file discovery and
// live inspector reporting. Selected tests and suites run their containing files,
// not an exact test-name filter.
package bun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

// Adapter integrates Bun's native tests. Runtime protocol IDs belong to one run;
// only stable source locations and containing files persist between runs.
type Adapter struct {
	mu          sync.RWMutex
	locs        map[string]event.Location
	files       map[string]string
	entrypoints map[string]string // Canonical file to its discovered runnable alias.
	diagnostic  bool
}

// New returns a ready Bun adapter.
func New() *Adapter {
	return &Adapter{locs: make(map[string]event.Location), files: make(map[string]string)}
}

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "bun" }

const testFilePattern = `(?:\.test|_test|\.spec|_spec)\.(?:js|jsx|ts|tsx|mjs|cjs|mts|cts)$`

var (
	testFileRe        = regexp.MustCompile(testFilePattern)
	runtimeTestFileRe = regexp.MustCompile(`(?i:(?:\.test|_test|\.spec|_spec)\.(?:js|jsx|ts|tsx|mjs|cjs|mts|cts))$`)
	skipDirs          = map[string]bool{
		"node_modules": true, "vendor": true, "testdata": true,
		"dist": true, "build": true, "coverage": true,
	}
)

// Detect uses the nearest package.json or bunfig.toml boundary. A Bun package
// manager or lockfile alone is not evidence that the native test runner is used.
func (a *Adapter) Detect(dir string) (adapter.Detection, bool) {
	abs, err := absolutePath(dir)
	if err != nil {
		return adapter.Detection{}, false
	}
	root := abs
	for candidate, physical := abs, ""; ; {
		if projectMarker(candidate, "package.json") || projectMarker(candidate, "bunfig.toml") {
			root = candidate
			break
		}
		if physical == "" {
			physical = identityPath(candidate)
		}
		physicalParent := filepath.Dir(physical)
		if physicalParent == physical {
			break
		}
		// Retain the supplied spelling when its lexical parent is also the
		// filesystem parent; a symlink or link/.. can make them differ.
		parent := filepath.Dir(candidate)
		if identityPath(parent) != physicalParent {
			parent = physicalParent
		}
		candidate, physical = parent, physicalParent
	}
	if packageRunsBunTests(root) {
		return adapter.Detection{RootDir: root}, true
	}
	config, err := readTestConfig(root)
	if err == nil && config.Test != nil {
		return adapter.Detection{RootDir: root}, true
	}
	found := false
	_ = walkTestFiles(context.Background(), root, func(path string) error {
		contents, err := os.ReadFile(path)
		if err == nil && importsBunTests(string(contents), path) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if !found {
		return adapter.Detection{}, false
	}
	return adapter.Detection{RootDir: root}, true
}

func projectMarker(dir, name string) bool {
	return checkProjectMarker(joinPath(dir, name)) == nil
}

func checkProjectMarker(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return &os.PathError{Op: "read", Path: path, Err: fs.ErrInvalid}
	}
	return nil
}

func packageRunsBunTests(root string) bool {
	path := joinPath(root, "package.json")
	if checkProjectMarker(path) != nil {
		return false
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var pkg bunPackageManifest
	if json.Unmarshal(contents, &pkg) != nil {
		contents = normalizeBunPackageJSON(contents)
		if contents == nil || json.Unmarshal(contents, &pkg) != nil {
			return false
		}
	}
	var scripts bunPackageScripts
	if json.Unmarshal(pkg["scripts"], &scripts) != nil {
		return false
	}
	for _, command := range scripts {
		if runsBunTests(command) {
			return true
		}
	}
	return false
}

// Bun's top-level package lookups retain the first duplicate property.
type bunPackageManifest map[string]json.RawMessage

func (pkg *bunPackageManifest) UnmarshalJSON(contents []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(contents))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("Bun package manifest must be an object")
	}
	properties := make(bunPackageManifest)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		name := key.(string)
		if _, exists := properties[name]; !exists {
			properties[name] = value
		}
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	*pkg = properties
	return nil
}

// Bun ignores unusable script values, retaining the last nonempty string for
// each name rather than allowing a later null or empty value to erase it.
type bunPackageScripts map[string]string

func (scripts *bunPackageScripts) UnmarshalJSON(contents []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(contents))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("Bun package scripts must be an object")
	}
	commands := make(bunPackageScripts)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		var command string
		if name := key.(string); name != "" && json.Unmarshal(value, &command) == nil && command != "" {
			commands[name] = command
		}
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	*scripts = commands
	return nil
}

// Normalize Bun's manifest extensions only after strict decoding fails. Native
// parsing consumes the leading value and one lookahead token, not the rest of
// the input. Validate lookahead strings/comments without parsing the contents
// of a following object or array. Compact into the owned buffer until needed.
func normalizeBunPackageJSON(contents []byte) []byte {
	contents = bytes.TrimPrefix(contents, []byte("\xef\xbb\xbf"))
	out := contents[:0]
	separate := false
	grow := func() {
		if !separate {
			buffer := make([]byte, len(out), len(out)+3*(len(contents)-len(out)))
			copy(buffer, out)
			out = buffer
			separate = true
		}
	}
	comma := -1
	valueEnd := false
	depth, completed := 0, 0
	for i := 0; i < len(contents); {
		if completed > 0 {
			i = bunPackageTriviaEnd(contents, i)
			if i < 0 {
				return nil
			}
			if i == len(contents) {
				return out[:completed]
			}
			c := contents[i]
			number := c >= '0' && c <= '9' ||
				c == '.' && i+1 < len(contents) && contents[i+1] >= '0' && contents[i+1] <= '9'
			if c != '"' && c != '\'' && !number {
				// Punctuation (including an opening container or unary minus)
				// and identifiers are single lexer tokens. Their subsequent
				// contents are never parsed after the leading value completes.
				if c == '\\' || c < ' ' {
					return nil
				}
				return out[:completed]
			}
		}
		if c := contents[i]; c == '-' || c == '.' || c >= '0' && c <= '9' {
			number, width := normalizeBunPackageNumber(contents[i:], completed > 0)
			if width == 0 {
				return nil
			}
			if completed > 0 {
				if !json.Valid(number) {
					return nil
				}
				return out[:completed]
			}
			if len(number) > width {
				grow()
			}
			out = append(out, number...)
			i += width
			comma = -1
			valueEnd = true
			continue
		}
		switch contents[i] {
		case '"', '\'':
			quote := contents[i]
			tokenStart := len(out)
			out = append(out, '"')
			i++
			start := i
			for i < len(contents) && contents[i] != quote {
				if contents[i] == '\\' {
					if i+1 >= len(contents) {
						return nil
					}
					escape := contents[i+1]
					if escape == 'x' || escape == 'v' {
						out = append(out, contents[start:i]...)
						grow()
						if escape == 'x' {
							if i+3 >= len(contents) {
								return nil
							}
							if _, ok := shellHexDigit(contents[i+2]); !ok {
								return nil
							}
							if _, ok := shellHexDigit(contents[i+3]); !ok {
								return nil
							}
							out = append(out, '\\', 'u', '0', '0', contents[i+2], contents[i+3])
							i += 4
						} else {
							out = append(out, '\\', 'u', '0', '0', '0', 'b')
							i += 2
						}
						start = i
						continue
					}
					i += 2 // Leave standard JSON escapes for the strict decoder.
					continue
				}
				if quote == '\'' && contents[i] == '"' {
					out = append(out, contents[start:i]...)
					grow()
					out = append(out, '\\', '"')
					i++
					start = i
					continue
				}
				i++
			}
			if i >= len(contents) {
				return nil
			}
			out = append(out, contents[start:i]...)
			out = append(out, '"')
			i++
			if completed > 0 {
				if !json.Valid(out[tokenStart:]) {
					return nil
				}
				return out[:completed]
			}
			comma = -1
			valueEnd = true
			continue
		case '/':
			if i+1 < len(contents) && contents[i+1] == '/' {
				i += 2
				for i < len(contents) {
					r, width := utf8.DecodeRune(contents[i:])
					if r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029' {
						break
					}
					i += width
				}
			} else if i+1 < len(contents) && contents[i+1] == '*' {
				i += 2
				for i+1 < len(contents) && (contents[i] != '*' || contents[i+1] != '/') {
					i++
				}
				if i+1 >= len(contents) {
					return nil
				}
				i += 2
			} else {
				out = append(out, contents[i])
				i++
				comma = -1
				continue
			}
			out = append(out, ' ')
			continue
		case '{', '[':
			depth++
			comma = -1
			valueEnd = false
		case ':':
			comma = -1
			valueEnd = false
		case ',':
			if !valueEnd {
				return nil
			}
			comma = len(out)
			valueEnd = false
		case '}', ']':
			if comma >= 0 {
				out[comma] = ' '
			}
			comma = -1
			depth--
			valueEnd = true
			if depth == 0 {
				completed = len(out) + 1
			}
		case ' ', '\t', '\r', '\n', '\v', '\f':
			out = append(out, ' ')
			i++
			continue
		default:
			if contents[i] >= utf8.RuneSelf {
				r, width := utf8.DecodeRune(contents[i:])
				if unicode.Is(unicode.Zs, r) || r == '\u2028' || r == '\u2029' || r == '\ufeff' {
					out = append(out, ' ')
					i += width
					continue
				}
			}
			comma = -1
			valueEnd = true
		}
		out = append(out, contents[i])
		i++
	}
	return out
}

// Preserve numeric values while converting native literal spellings to JSON.
// Lookahead validates one lexer token rather than a complete JSON value.
// Ordinary JSON numbers borrow their original bytes without an allocation.
func normalizeBunPackageNumber(source []byte, lookahead bool) ([]byte, int) {
	i := 0
	negative := source[0] == '-'
	if negative {
		i = bunPackageTriviaEnd(source, i+1)
	}
	if i < 0 || i == len(source) {
		return nil, 0
	}
	start := i
	if source[i] == '0' && i+1 < len(source) {
		base := 0
		switch source[i+1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			i += 2
			end, _ := bunPackageDigits(source, i, base)
			if end <= i || !bunPackageNumberEnd(source, end, lookahead) {
				return nil, 0
			}
			return bunPackageInteger(source[i:end], base, negative), end
		}
	}
	integerEnd, separated := bunPackageDigits(source, i, 10)
	if integerEnd < 0 {
		return nil, 0
	}
	i = integerEnd
	if lookahead && integerEnd-start > 1 && source[start] == '0' && source[start+1] <= '7' &&
		i < len(source) && source[i] == '.' {
		return normalizeBunPackageNumber(source[:i], false)
	}
	fractionStart, fractionEnd := -1, -1
	if i < len(source) && source[i] == '.' {
		i++
		fractionStart = i
		var separator bool
		fractionEnd, separator = bunPackageDigits(source, i, 10)
		if fractionEnd < 0 || integerEnd == start && fractionEnd == i {
			return nil, 0
		}
		separated = separated || separator
		i = fractionEnd
	} else if integerEnd == start {
		return nil, 0
	}
	exponent := -1
	if i < len(source) && (source[i] == 'e' || source[i] == 'E') {
		exponent = i
		i++
		if i < len(source) && (source[i] == '-' || source[i] == '+') {
			i++
		}
		end, separator := bunPackageDigits(source, i, 10)
		if end <= i {
			return nil, 0
		}
		separated = separated || separator
		i = end
	}
	if !bunPackageNumberEnd(source, i, lookahead) {
		return nil, 0
	}
	leadingZero := integerEnd-start > 1 && source[start] == '0'
	if leadingZero && source[start+1] <= '7' && (fractionStart >= 0 || exponent >= 0) {
		// Native lexing commits to an integer after the initial octal prefix,
		// even when later digits (078) make its value decimal.
		return nil, 0
	}
	if leadingZero {
		octal := true
		for _, c := range source[start:integerEnd] {
			if c == '_' {
				return nil, 0
			}
			octal = octal && c <= '7'
		}
		if octal {
			if fractionStart >= 0 || exponent >= 0 {
				return nil, 0
			}
			return bunPackageInteger(source[start:integerEnd], 8, negative), i
		}
	}
	if !leadingZero && !separated && integerEnd > start &&
		(fractionStart < 0 || fractionEnd > fractionStart) {
		if negative && start > 1 {
			// The normalizer owns this buffer. Compact trivia without
			// allocating a second spelling of an ordinary number.
			copy(source[1:], source[start:i])
			return source[:1+i-start], i
		}
		return source[:i], i
	}
	out := make([]byte, 0, i-start+3)
	if negative {
		out = append(out, '-')
	}
	integer := bytes.TrimLeft(source[start:integerEnd], "0")
	if len(integer) == 0 {
		out = append(out, '0')
	} else {
		for _, c := range integer {
			if c != '_' {
				out = append(out, c)
			}
		}
	}
	if fractionStart >= 0 {
		out = append(out, '.')
		if fractionStart == fractionEnd {
			out = append(out, '0')
		} else {
			for _, c := range source[fractionStart:fractionEnd] {
				if c != '_' {
					out = append(out, c)
				}
			}
		}
	}
	if exponent >= 0 {
		for _, c := range source[exponent:i] {
			if c != '_' {
				out = append(out, c)
			}
		}
	}
	return out, i
}

// A native unary minus can be separated from its numeric operand by trivia.
func bunPackageTriviaEnd(source []byte, i int) int {
	for i < len(source) {
		switch source[i] {
		case ' ', '\t', '\r', '\n', '\v', '\f':
			i++
			continue
		case '/':
			if i+1 < len(source) && source[i+1] == '/' {
				i += 2
				for i < len(source) {
					r, width := utf8.DecodeRune(source[i:])
					if r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029' {
						break
					}
					i += width
				}
				continue
			}
			if i+1 < len(source) && source[i+1] == '*' {
				end := bytes.Index(source[i+2:], []byte("*/"))
				if end < 0 {
					return -1
				}
				i += end + 4
				continue
			}
		default:
			if source[i] >= utf8.RuneSelf {
				r, width := utf8.DecodeRune(source[i:])
				if unicode.Is(unicode.Zs, r) || r == '\u2028' || r == '\u2029' || r == '\ufeff' {
					i += width
					continue
				}
			}
		}
		break
	}
	return i
}

func bunPackageDigits(source []byte, start, base int) (int, bool) {
	i, separated := start, false
	for i < len(source) {
		if value, ok := shellHexDigit(source[i]); ok && int(value) < base {
			i++
			continue
		}
		if source[i] != '_' {
			break
		}
		if i == start || i+1 == len(source) {
			return -1, false
		}
		if value, ok := shellHexDigit(source[i+1]); !ok || int(value) >= base {
			return -1, false
		}
		separated = true
		i++
	}
	return i, separated
}

func bunPackageNumberEnd(source []byte, end int, lookahead bool) bool {
	if end == len(source) {
		return true
	}
	if lookahead {
		r, _ := utf8.DecodeRune(source[end:])
		// The next token is not consumed, but identifiers and invalid radix
		// digits cannot be attached to the numeric token itself.
		return !(r >= '0' && r <= '9' || r == '$' || r == '_' ||
			unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) || unicode.Is(unicode.Other_ID_Start, r))
	}
	if strings.ContainsRune(",]}/ \t\r\n\v\f", rune(source[end])) {
		return true
	}
	r, _ := utf8.DecodeRune(source[end:])
	return unicode.Is(unicode.Zs, r) || r == '\u2028' || r == '\u2029' || r == '\ufeff'
}

func bunPackageInteger(digits []byte, base int, negative bool) []byte {
	if bytes.IndexByte(digits, '_') >= 0 {
		digits = bytes.ReplaceAll(digits, []byte("_"), nil)
	}
	out := make([]byte, 0, 21)
	if negative {
		out = append(out, '-')
	}
	if value, err := strconv.ParseUint(string(digits), base, 64); err == nil {
		return strconv.AppendUint(out, value, 10)
	}
	var value big.Int
	value.SetString(string(digits), base) // Digits were validated before conversion.
	return value.Append(out, 10)
}

type bunConfig struct {
	Test *bunTestConfig
}

type bunTestConfig struct {
	Root string
}

func readTestConfig(root string) (bunConfig, error) {
	var config bunConfig
	// Struct decoding is case-insensitive, unlike Bun's exact test/root keys.
	var document map[string]any
	path := joinPath(root, "bunfig.toml")
	err := checkProjectMarker(path)
	if err == nil {
		var contents []byte
		contents, err = os.ReadFile(path)
		if err == nil {
			document, err = decodeBunConfig(string(contents))
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, fmt.Errorf("read Bun test configuration: %w", err)
	}
	// Native Bun ignores scalar and array-valued test entries entirely.
	if fields, ok := document["test"].(map[string]any); ok {
		config.Test = &bunTestConfig{}
		// Bun ignores non-string roots and keeps its default project root.
		if value, ok := fields["root"].(string); ok {
			config.Test.Root = value
		}
	}
	return config, nil
}

// Bun permits native bare keys and string values, quoted-key colon assignments,
// same-line assignments, native strings and reopened tables. Normalize those
// extensions, then let BurntSushi validate duplicates and remaining scalar syntax.
// Decode reopened declarations once in source order without retaining snapshots.
func decodeBunConfig(source string) (map[string]any, error) {
	source = strings.TrimPrefix(source, "\xef\xbb\xbf")
	if strings.ContainsAny(source, "\r\u2028\u2029") {
		var normalized strings.Builder
		copied := 0
		scanBunConfig(source, func(start, width int) {
			if normalized.Cap() == 0 {
				normalized.Grow(len(source))
			}
			normalized.WriteString(source[copied:start])
			normalized.WriteByte('\n')
			copied = start + width
		}, nil)
		if normalized.Cap() != 0 {
			normalized.WriteString(source[copied:])
			source = normalized.String()
		}
	}
	var err error
	source, err = normalizeBunConfigValues(source)
	if err != nil {
		return nil, err
	}
	var document map[string]any
	_, originalErr := toml.Decode(source, &document)
	if originalErr == nil {
		return document, nil
	}

	var headers []int
	scanBunConfig(source, nil, func(start int) { headers = append(headers, start) })
	if len(headers) == 0 {
		return nil, originalErr
	}
	document = make(map[string]any)
	start, line := 0, 1
	for section := range len(headers) + 1 {
		end := len(source)
		if section < len(headers) {
			end = headers[section]
		}
		var fields map[string]any
		metadata, err := toml.Decode(source[start:end], &fields)
		if err != nil {
			// Keep the decoder's original input and positions paired for its
			// detailed diagnostics; identify the section's document offset.
			return nil, fmt.Errorf("Bun configuration section starting at line %d: %w", line, err)
		}
		if section == 0 {
			document = fields
			if document == nil {
				document = make(map[string]any)
			}
		} else {
			key := metadata.Keys()[0] // The independently decoded header.
			array := strings.HasPrefix(source[start:], "[[")
			target, err := bunConfigSection(document, key, array)
			if err != nil {
				return nil, err
			}
			values := fields
			for _, part := range key {
				switch value := values[part].(type) {
				case map[string]any:
					values = value
				case []map[string]any:
					values = value[len(value)-1]
				}
			}
			if err := mergeBunConfigTable(target, values, key, &metadata, key); err != nil {
				return nil, err
			}
		}
		line += strings.Count(source[start:end], "\n")
		start = end
	}
	return document, nil
}

// Quote native key spellings and bare string values for strict TOML. Multiline
// strings preserve native newline bytes unless Bun's escape pass folds them.
// Leave malformed scalars for strict validation.
func normalizeBunConfigValues(source string) (string, error) {
	var out strings.Builder
	copied := 0
	replace := func(start, end int, text string) {
		if out.Cap() == 0 {
			out.Grow(len(source))
		}
		out.WriteString(source[copied:start])
		out.WriteString(text)
		copied = end
	}
	var quote byte
	var containers []byte
	triple, comment, value := false, false, false
	literalBasic, basicEscapes := false, false
	stringStart := 0
	fresh, key, assigned := true, true, false
	for i := 0; i < len(source); {
		c := source[i]
		if quote != 0 {
			if triple && c == '\r' {
				end, newline := i+1, `\r`
				if quote == '"' && basicEscapes {
					newline = `\n`
					if end < len(source) && source[end] == '\n' {
						end++
					}
				}
				replace(i, end, newline)
				i = end
				continue
			}
			if literalBasic && (c == '\\' || c == '"') {
				replace(i, i+1, "\\"+string(c))
			}
			if quote == '"' && c == '\\' {
				end := i + 1
				if triple && end < len(source) {
					continuation := true
					switch source[end] {
					case '\n', '\r':
						end++
						if source[end-1] == '\r' && end < len(source) && source[end] == '\n' {
							end++
						}
					case ' ', '\t':
						// Bun discards the slash, retaining this whitespace.
					case 0xe2:
						if end+2 < len(source) && source[end+1] == 0x80 && (source[end+2] == 0xa8 || source[end+2] == 0xa9) {
							end += 3
						} else {
							continuation = false
						}
					default:
						continuation = false
					}
					if continuation {
						// Do not expose a leading newline for TOML to trim.
						if i == stringStart && end < len(source) && (source[end] == '\n' || source[end] == '\r') {
							next := end + 1
							if source[end] == '\r' && next < len(source) && source[next] == '\n' {
								next++
							}
							replace(i, next, "\\n")
							end = next
						} else {
							replace(i, end, "")
							if i == stringStart {
								stringStart = end
							}
						}
						i = end
						continue
					}
				}
				if triple && end < len(source) && source[end] == 'x' {
					return "", fmt.Errorf("Bun configuration: hex escape is not allowed in a multiline basic string at byte %d", i)
				}
				if text, next := normalizeBunConfigEscape(source, i, triple); next > i {
					replace(i, next, text)
					i = next
					continue
				}
				if end+1 < len(source) && source[end] == 'u' && source[end+1] == '{' {
					digits := end + 2
					next, codepoint := digits, rune(0)
					for next < len(source) {
						digit, ok := shellHexDigit(source[next])
						if !ok {
							break
						}
						if codepoint > (utf8.MaxRune-rune(digit))/16 {
							break
						}
						codepoint = codepoint*16 + rune(digit)
						next++
					}
					if next > digits && next < len(source) && source[next] == '}' && utf8.ValidRune(codepoint) {
						replace(i, next+1, fmt.Sprintf(`\U%08X`, codepoint))
						i = next + 1
						continue
					}
				}
				i = min(i+2, len(source))
				continue
			}
			if c == quote {
				if !triple {
					if key {
						// A colon is assignment syntax only after a quoted
						// key segment, never inside a bare key or value.
						end := i + 1
						for end < len(source) && (source[end] == ' ' || source[end] == '\t') {
							end++
						}
						if end < len(source) && source[end] == ':' {
							replace(end, end+1, "=")
							quote = 0
							value, key = true, false
							if len(containers) == 0 {
								assigned = true
							}
							i = end + 1
							continue
						}
					}
					quote = 0
				} else if i+2 < len(source) && source[i+1] == quote && source[i+2] == quote {
					start := i
					for i+1 < len(source) && source[i+1] == quote {
						i++
					}
					if literalBasic {
						count := i - start + 1
						closing := strings.Repeat("'", count-3) + `"""`
						if count > 5 {
							// Preserve strict rejection of overlong delimiters.
							closing = strings.Repeat(`"`, count)
						}
						replace(start, i+1, closing)
						literalBasic = false
					}
					quote = 0
				}
			}
			i++
			continue
		}
		if c == '\n' {
			comment = false
			fresh = true
			if len(containers) == 0 {
				value, key, assigned = false, true, false
			}
		}
		if comment {
			i++
			continue
		}
		lineStart := fresh
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			fresh = false
		}
		if assigned && !value && !key && len(containers) == 0 {
			end := i
			for end < len(source) && (source[end] == ' ' || source[end] == '\t') {
				end++
			}
			if bunConfigAssignmentAt(source, end) {
				replace(i, end, "\n")
				value, key, assigned = false, true, false
			}
			if end > i {
				i = end
				continue
			}
		}
		switch c {
		case '#':
			comment = true
		case ';':
			if lineStart {
				replace(i, i+1, "#")
				comment = true
			}
		case '"', '\'':
			quote, triple, value = c, false, false
			if i+2 < len(source) && source[i+1] == c && source[i+2] == c {
				triple = true
				i += 2
			}
			stringStart = i + 1
			basicEscapes = false
			if triple {
				hasCR := false
				for next := stringStart; next < len(source); next++ {
					if source[next] == c && next+2 < len(source) && source[next+1] == c && source[next+2] == c {
						break
					}
					hasCR = hasCR || source[next] == '\r'
					if c == '"' && source[next] == '\\' {
						basicEscapes = true
						next++
					}
				}
				if c == '\'' && (hasCR || stringStart < len(source) && source[stringStart] == '\n') {
					// Literal strings retain CR and CRLF bytes, unlike TOML's
					// newline folding. Escape only after changing delimiters.
					replace(i-2, i+1, `"""`)
					literalBasic = true
				}
			}
			if triple && stringStart < len(source) && (source[stringStart] == '\n' || source[stringStart] == '\r') {
				// Bun retains the first newline; strict TOML trims it.
				newline := `\n`
				end := stringStart + 1
				if source[stringStart] == '\r' && !basicEscapes {
					newline = `\r`
				} else if source[stringStart] == '\r' && end < len(source) && source[end] == '\n' {
					end++
				}
				replace(stringStart, end, newline)
				i = end - 1
			}
		case '=':
			value, key = true, false
			if len(containers) == 0 {
				assigned = true
			}
		case '[', '{':
			if value || len(containers) > 0 {
				containers = append(containers, c)
			}
			key = c == '{' || c == '[' && len(containers) == 0
			value = c == '[' && value
		case ']', '}':
			if len(containers) > 0 {
				containers = containers[:len(containers)-1]
			}
			value, key = false, false
		case ',':
			value = len(containers) > 0 && containers[len(containers)-1] == '['
			key = len(containers) > 0 && containers[len(containers)-1] == '{'
		case ' ', '\t', '\r', '\n':
		default:
			if key && (c == '.' && i+1 < len(source) && source[i+1] >= '0' && source[i+1] <= '9' || c >= '0' && c <= '9') {
				// A native numeric key is one segment, including its decimal
				// point and original spelling, not a dotted TOML key.
				end := i + 1
				for end < len(source) {
					c := source[end]
					if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '.' || c == '_' || c == '+' || c == '-') {
						break
					}
					end++
				}
				number := []byte(source[i:end])
				if _, width := normalizeBunPackageNumber(number, true); width > 0 {
					replace(i, i, `"`)
					replace(i+width, i+width, `"`)
					i += width
					continue
				}
				return "", fmt.Errorf("Bun configuration: invalid numeric key at byte %d", i)
			}
			if value && (c == '.' || c == '+' || c == '-' || c >= '0' && c <= '9') {
				operand := i
				if c == '+' || c == '-' {
					next := i + 1
					for next < len(source) && (source[next] == ' ' || source[next] == '\t') {
						next++
					}
					if next < len(source) && (source[next] == '.' || source[next] >= '0' && source[next] <= '9') {
						operand = next
					}
				}
				end := operand + 1
				for end < len(source) && !strings.ContainsRune(" \t\r\n#;,]}\"'[{", rune(source[end])) {
					end++
				}
				token := source[i:end]
				normalized := token
				if operand > i+1 {
					normalized = source[i:i+1] + source[operand:end]
				}
				unsigned := strings.TrimPrefix(strings.TrimPrefix(normalized, "+"), "-")
				dot := strings.IndexByte(unsigned, '.')
				integerExtension := len(unsigned) > 1 && unsigned[0] == '0' &&
					(unsigned[1] >= '0' && unsigned[1] <= '9' ||
						strings.ContainsRune("XOB", rune(unsigned[1])) ||
						normalized[0] == '+' || normalized[0] == '-')
				if integerExtension || dot == 0 || dot > 0 && (dot+1 == len(unsigned) || unsigned[dot+1] == 'e' || unsigned[dot+1] == 'E') {
					// Validate native integer spellings and incomplete decimal
					// points before passing ordinary scalars to strict TOML.
					number := []byte(strings.TrimPrefix(normalized, "+"))
					if numberValue, width := normalizeBunPackageNumber(number, false); width == len(number) && width > 0 {
						normalized = string(numberValue)
					}
				}
				// Native numeric values are f64, not bounded TOML int64.
				// Validate wide integers before spelling them as floats.
				if len(normalized) >= 19 && !strings.ContainsAny(normalized, ".eE") {
					number := []byte(strings.TrimPrefix(normalized, "+"))
					if integer, width := normalizeBunPackageNumber(number, false); width == len(number) && width > 0 {
						if _, err := strconv.ParseInt(string(integer), 10, 64); errors.Is(err, strconv.ErrRange) {
							value, err := strconv.ParseFloat(string(integer), 64)
							if err == nil || errors.Is(err, strconv.ErrRange) {
								normalized = strconv.FormatFloat(value, 'e', -1, 64)
								if normalized == "+Inf" {
									normalized = "+inf"
								} else if normalized == "-Inf" {
									normalized = "-inf"
								}
							}
						}
					}
				}
				if strings.ContainsAny(normalized, ".eE") {
					if floating, err := strconv.ParseFloat(normalized, 64); errors.Is(err, strconv.ErrRange) {
						// ParseFloat accepts native-invalid separators. Validate
						// the complete lexeme before translating f64 overflow.
						number := []byte(strings.TrimPrefix(normalized, "+"))
						if _, width := normalizeBunPackageNumber(number, false); width == len(number) && width > 0 {
							if floating > 0 {
								normalized = "+inf"
							} else if floating < 0 {
								normalized = "-inf"
							}
						}
					}
				}
				if normalized != token {
					replace(i, end, normalized)
				}
				i = end
				value = false
				continue
			}
			if (value || key) && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$' || c == '@') {
				end := i + 1
				for end < len(source) {
					c := source[end]
					if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$' || c == '-' || c == ':') {
						break
					}
					end++
				}
				word := source[i:end]
				if key {
					if strings.ContainsAny(word, "$@:") {
						replace(i, i, `"`)
						replace(end, end, `"`)
					}
				} else {
					switch word {
					case "true", "false":
						// Retain strict TOML's existing boolean validation.
					default:
						replace(i, i, `"`)
						replace(end, end, `"`)
					}
				}
				i = end
				value = false
				continue
			}
			value = false
		}
		i++
	}
	if out.Cap() == 0 {
		return source, nil
	}
	out.WriteString(source[copied:])
	return out.String(), nil
}

// Recognize only a complete key followed by an assignment. The caller already
// tracks complete value tokens and containers, so adjacent declarations can be
// separated without splitting strings, arrays, inline tables or malformed scalars.
func bunConfigAssignmentAt(source string, i int) bool {
	for i < len(source) {
		quoted := source[i] == '"' || source[i] == '\''
		if quoted {
			quote := source[i]
			i++
			for i < len(source) && source[i] != quote {
				if source[i] == '\n' || source[i] == '\r' {
					return false
				}
				if quote == '"' && source[i] == '\\' {
					i++
				}
				i++
			}
			if i >= len(source) {
				return false
			}
			i++
		} else {
			start := i
			for i < len(source) {
				c := source[i]
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '$' || c == '@' && i == start || c == ':') {
					break
				}
				i++
			}
			if i == start {
				return false
			}
		}
		for i < len(source) && (source[i] == ' ' || source[i] == '\t') {
			i++
		}
		if i == len(source) {
			return false
		}
		if source[i] == '=' || quoted && source[i] == ':' {
			return true
		}
		if source[i] != '.' {
			return false
		}
		i++
		for i < len(source) && (source[i] == ' ' || source[i] == '\t') {
			i++
		}
	}
	return false
}

// Bun's basic strings use its native lexer escapes, including the swapped
// tab/form-feed mapping and JavaScript identity, hex and legacy octal escapes.
// Leave malformed sequences untouched so the strict decoder rejects them.
func normalizeBunConfigEscape(source string, start int, multiline bool) (string, int) {
	i := start + 1
	if i >= len(source) {
		return "", 0
	}
	c := source[i]
	switch c {
	case 'f':
		return `\t`, i + 1
	case 't':
		return `\f`, i + 1
	case 'v':
		return `\u000B`, i + 1
	case 'x':
		if multiline || i+2 >= len(source) {
			return "", 0
		}
		if _, ok := shellHexDigit(source[i+1]); !ok {
			return "", 0
		}
		if _, ok := shellHexDigit(source[i+2]); !ok {
			return "", 0
		}
		return `\u00` + source[i+1:i+3], i + 3
	case '0', '1', '2', '3', '4', '5', '6', '7':
		value := int(c - '0')
		end := i + 1
		if end >= len(source) || source[end] == '"' {
			if value == 0 {
				return `\u0000`, end
			}
			return "", 0
		}
		if source[end] >= '0' && source[end] <= '7' {
			value = value*8 + int(source[end]-'0')
			end++
			if end >= len(source) || source[end] == '"' {
				return "", 0
			}
			if source[end] >= '0' && source[end] <= '7' {
				if next := value*8 + int(source[end]-'0'); next < 256 {
					value = next
					end++
				}
			} else if source[end] == '8' || source[end] == '9' {
				return "", 0
			}
		} else if source[end] == '8' || source[end] == '9' {
			return "", 0
		}
		return fmt.Sprintf(`\u%04X`, value), end
	case 'b', 'n', 'r', '"', '\\', 'u', '\r', '\n':
		return "", 0
	default:
		r, width := utf8.DecodeRuneInString(source[i:])
		if r == '\u2028' || r == '\u2029' {
			return "", 0
		}
		return source[i : i+width], i + width
	}
}

// Track strings, comments and bracket nesting without interpreting TOML values.
// Bun accepts bare CR and Unicode line separators as syntax newlines, but their
// bytes inside quoted keys or values must be left to the strict decoder.
func scanBunConfig(source string, separator func(int, int), header func(int)) {
	var quote byte
	triple, comment, fresh := false, false, true
	depth := 0
	for i := 0; i < len(source); {
		c := source[i]
		if quote != 0 {
			if quote == '"' && c == '\\' {
				i++
				if i < len(source) {
					i++
				}
				continue
			}
			if c == quote {
				if !triple {
					quote = 0
				} else if i+2 < len(source) && source[i+1] == quote && source[i+2] == quote {
					for i+1 < len(source) && source[i+1] == quote {
						i++
					}
					quote = 0
				}
			}
			i++
			continue
		}
		width := 0
		switch {
		case c == '\n':
			width = 1
		case c == '\r':
			width = 1
			if i+1 < len(source) && source[i+1] == '\n' {
				width = 2
			} else if separator != nil {
				separator(i, width)
			}
		case c == 0xe2 && i+2 < len(source) && source[i+1] == 0x80 && (source[i+2] == 0xa8 || source[i+2] == 0xa9):
			width = 3
			if separator != nil {
				separator(i, width)
			}
		}
		if width != 0 {
			comment, fresh = false, true
			i += width
			continue
		}
		if comment {
			i++
			continue
		}
		if c == '#' || c == ';' && fresh {
			comment = true
		} else if c == '"' || c == '\'' {
			quote, triple, fresh = c, false, false
			if i+2 < len(source) && source[i+1] == c && source[i+2] == c {
				triple = true
				i += 2
			}
		} else {
			if c == '[' && fresh && depth == 0 && header != nil {
				header(i)
			}
			switch c {
			case '[', '{':
				depth++
			case ']', '}':
				depth--
			}
			if c != ' ' && c != '\t' {
				fresh = false
			}
		}
		i++
	}
}

// Resolve against the current array element now, rather than retaining a path
// that would accidentally resolve to a later element at the end of decoding.
func bunConfigSection(document map[string]any, key toml.Key, array bool) (map[string]any, error) {
	table := document
	for i, part := range key {
		last := i == len(key)-1
		value, exists := table[part]
		if !exists {
			next := make(map[string]any)
			if last && array {
				table[part] = []map[string]any{next}
			} else {
				table[part] = next
			}
			table = next
			continue
		}
		switch value := value.(type) {
		case map[string]any:
			if last && array {
				return nil, fmt.Errorf("cannot redefine Bun configuration table %s as an array", key)
			}
			table = value
		case []map[string]any:
			if last {
				if !array {
					return nil, fmt.Errorf("cannot reopen Bun configuration array %s as a table", key)
				}
				next := make(map[string]any)
				table[part] = append(value, next)
				table = next
			} else {
				table = value[len(value)-1]
			}
		default:
			return nil, fmt.Errorf("cannot reopen Bun configuration key %s as a table", key)
		}
	}
	return table, nil
}

func mergeBunConfigTable(target, fields map[string]any, key toml.Key, metadata *toml.MetaData, sourceKey toml.Key) error {
	for name, value := range fields {
		existing, exists := target[name]
		if !exists {
			target[name] = value
			continue
		}
		path := append(append(toml.Key(nil), key...), name)
		left, leftTable := existing.(map[string]any)
		right, rightTable := value.(map[string]any)
		if !leftTable || !rightTable {
			return fmt.Errorf("Bun configuration key %s has already been defined", path)
		}
		var sourcePath toml.Key
		if metadata != nil {
			sourcePath = append(append(toml.Key(nil), sourceKey...), name)
			// Reopened section keys cannot contain explicit subtable headers:
			// a Hash type here is an assigned inline table, not an implicit
			// container created by a dotted key.
			if metadata.Type(sourcePath...) == "Hash" {
				return fmt.Errorf("Bun configuration key %s has already been defined", path)
			}
		}
		if err := mergeBunConfigTable(left, right, path, metadata, sourcePath); err != nil {
			return err
		}
	}
	return nil
}

// walkTestFiles is shared by import-based detection and static discovery. The
// root itself is never excluded, even when explicitly pointed into testdata.
func walkTestFiles(ctx context.Context, root string, visit func(string) error) error {
	return walkBunTestFiles(ctx, root, false, func(path string, _ fs.DirEntry) error { return visit(path) })
}

// Generated trees are cheap-discovery exclusions, not native Bun exclusions.
// Retain logical paths for execution while using physical directories to detect
// aliases and cycles. Ordinary directories need no extra realpath lookup.
func walkBunTestFiles(ctx context.Context, root string, generated bool, visit func(string, fs.DirEntry) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := absolutePath(root)
	if err != nil {
		return err
	}
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil
	}
	physicalRoot, err := canonicalPath(root)
	if err != nil {
		return err
	}
	filePattern := testFileRe
	if generated {
		// Bun discovers case-insensitive test suffixes, but exact positional
		// arguments require a lowercase supported extension.
		filePattern = runtimeTestFileRe
	}
	if !info.IsDir() {
		if !generated && !filePattern.MatchString(filepath.Base(root)) {
			return nil
		}
		// Keep an explicitly configured file alias runnable even when its
		// canonical target has no test suffix.
		info, err = os.Lstat(root)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		err = visit(root, fs.FileInfoToDirEntry(info))
		if err == fs.SkipAll {
			return nil
		}
		if err != nil {
			return err
		}
		return ctx.Err()
	}
	visited := make(map[string]bool)
	var candidateErr error
	var walk func(string, string) error
	walk = func(logical, physical string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if visited[physical] {
			return nil
		}
		visited[physical] = true
		entries, err := os.ReadDir(physical)
		if err != nil {
			if physical == physicalRoot {
				return err
			}
			if candidateErr == nil {
				candidateErr = err
			}
			return nil
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			excluded := strings.HasPrefix(name, ".") || skipDirs[name] && (!generated || name == "node_modules")
			directory := entry.IsDir()
			testFile := !directory && filePattern.MatchString(name)
			if excluded && (directory || !testFile) {
				continue
			}
			link := entry.Type()&os.ModeSymlink != 0
			if !directory && !link && (!testFile || !entry.Type().IsRegular()) {
				continue
			}
			physicalPath := filepath.Join(physical, name)
			path := physicalPath
			if logical != physical {
				path = filepath.Join(logical, name)
			}
			if link {
				info, err := os.Stat(physicalPath)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					// Non-test links that cannot resolve are not discovery
					// candidates. Keep real access errors and test-link errors.
					if !testFile && errors.Is(err, syscall.ELOOP) {
						continue
					}
					// Retain the access error without hiding valid sibling
					// candidates from detection or partial discovery.
					if candidateErr == nil {
						candidateErr = err
					}
					continue
				}
				directory = err == nil && info.IsDir()
				if err == nil && !directory && !info.Mode().IsRegular() {
					continue
				}
			}
			if directory {
				if excluded {
					continue
				}
				if link {
					physicalPath, err = canonicalPath(physicalPath)
					if err != nil {
						return err
					}
				}
				if err := walk(path, physicalPath); err != nil {
					return err
				}
			} else if testFile {
				if err := visit(path, entry); err != nil {
					return err
				}
			}
		}
		return ctx.Err()
	}
	err = walk(physicalRoot, physicalRoot)
	if err != nil && err != fs.SkipAll {
		return err
	}
	return candidateErr
}

// Bun reports canonical entrypoints, even for file symlinks. Validate cached
// runnable aliases before use, and recover missing test-suffixed aliases lazily.
func (a *Adapter) resolveEntrypoints(ctx context.Context, root string, files []string, aliasDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var missing map[string]bool
	for i, file := range files {
		a.mu.RLock()
		alias := a.entrypoints[file]
		a.mu.RUnlock()
		if alias != "" {
			if info, err := os.Stat(alias); err == nil && info.Mode().IsRegular() {
				if target, err := canonicalPath(alias); err == nil && target == file {
					files[i] = alias
					continue
				}
			}
			a.mu.Lock()
			if a.entrypoints[file] == alias {
				delete(a.entrypoints, file)
			}
			a.mu.Unlock()
		}
		if !runtimeTestFileRe.MatchString(filepath.Base(file)) {
			if missing == nil {
				missing = make(map[string]bool)
			}
			missing[file] = true
		}
	}
	if len(missing) == 0 {
		return a.normalizeEntrypointExtensions(ctx, files, aliasDir)
	}
	root, err := absolutePath(root)
	if err != nil {
		return err
	}
	root, err = canonicalPath(root)
	if err != nil {
		return err
	}
	config, err := readTestConfig(root)
	if err != nil {
		return err
	}
	roots := []string{root}
	if config.Test != nil && config.Test.Root != "" {
		testRoot := config.Test.Root
		if !filepath.IsAbs(testRoot) {
			testRoot = joinPath(root, testRoot)
		}
		if testRoot != root {
			roots = []string{testRoot, root}
		}
	}
	var aliases map[string]string
	for _, searchRoot := range roots {
		err := walkBunTestFiles(ctx, searchRoot, true, func(path string, entry fs.DirEntry) error {
			if entry.Type()&os.ModeSymlink == 0 {
				return nil
			}
			target, err := canonicalPath(path)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if missing[target] {
				if aliases == nil {
					aliases = make(map[string]string)
				}
				aliases[target] = path
				delete(missing, target)
				if len(missing) == 0 {
					return fs.SkipAll
				}
			}
			return nil
		})
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		// A walk retains unrelated candidate errors even after SkipAll. Once
		// every requested source has an alias, those errors cannot prevent
		// this selection from running.
		if len(missing) == 0 {
			break
		}
		if err != nil {
			return err
		}
	}
	if len(aliases) > 0 {
		a.mu.Lock()
		if a.entrypoints == nil {
			a.entrypoints = make(map[string]string)
		}
		for file, path := range aliases {
			a.entrypoints[file] = path
		}
		a.mu.Unlock()
		for i, file := range files {
			if alias := aliases[file]; alias != "" {
				files[i] = alias
			}
		}
	}
	return a.normalizeEntrypointExtensions(ctx, files, aliasDir)
}

// Preserve the loader extension of a runnable alias even when its canonical
// source is extensionless. Positional Bun arguments require lowercase loaders.
func (a *Adapter) normalizeEntrypointExtensions(ctx context.Context, files []string, aliasDir string) error {
	for i, file := range files {
		extension := filepath.Ext(file)
		lowerExtension := strings.ToLower(extension)
		if extension == lowerExtension || !runtimeTestFileRe.MatchString(filepath.Base(file)) {
			continue
		}
		source, err := canonicalPath(file)
		if err != nil {
			continue
		}
		// Only recover a source already observed by this adapter. In
		// particular, a stale alias cannot select its replacement target.
		a.mu.RLock()
		known := false
		for _, observed := range a.files {
			if observed == source {
				known = true
				break
			}
		}
		a.mu.RUnlock()
		if !known {
			continue
		}
		info, err := os.Lstat(source)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		alias := filepath.Join(aliasDir, fmt.Sprintf("selected-%d.test%s", i, lowerExtension))
		if err := os.Symlink(source, alias); err != nil {
			return fmt.Errorf("create Bun selected-file alias: %w", err)
		}
		// Bun resolves symlink imports against the source. Do not retain this
		// per-run path in entrypoints: its owner removes aliasDir after Run.
		files[i] = alias
	}
	return nil
}

// Discover emits only file roots without invoking Bun or importing project code.
// Bun remains authoritative about runtime-loaded files and advanced settings.
func (a *Adapter) Discover(ctx context.Context, dir string, emit adapter.Emit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := absolutePath(dir)
	if err != nil {
		return err
	}
	config, err := readTestConfig(root)
	if err != nil {
		return err
	}
	walkRoot, err := canonicalPath(root)
	if err != nil {
		return err
	}
	if config.Test != nil && config.Test.Root != "" {
		if filepath.IsAbs(config.Test.Root) {
			walkRoot = config.Test.Root
		} else {
			walkRoot = joinPath(walkRoot, config.Test.Root)
		}
	}
	return walkTestFiles(ctx, walkRoot, func(path string) error {
		id, abs, err := fileIdentity(root, path)
		if err != nil {
			return err
		}
		loc := event.Location{File: abs}
		a.mu.Lock()
		a.locs[id] = loc
		a.files[id] = abs
		if path != abs {
			if a.entrypoints == nil {
				a.entrypoints = make(map[string]string)
			}
			a.entrypoints[abs] = path
		}
		a.mu.Unlock()
		emit(event.NodeDiscovered(id, "", fileDisplayName(id), event.KindFile, &loc))
		return nil
	})
}

// Locate returns a cached source location for a stable node identity.
func (a *Adapter) Locate(nodeID string) (event.Location, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	loc, ok := a.locs[nodeID]
	return loc, ok
}
