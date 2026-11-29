package cargo

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nrf110/test-term/internal/event"
)

var (
	listSummary = regexp.MustCompile(`^([0-9]+) tests?, ([0-9]+) benchmarks?$`)
	docTiming   = regexp.MustCompile(`^all doctests ran in [0-9]+(?:\.[0-9]+)?s; merged doctests compilation took [0-9]+(?:\.[0-9]+)?s$`)
	docName     = regexp.MustCompile(`^(.+) - .*\(line ([0-9]+)\)$`)
	rustChar    = regexp.MustCompile(`^'(?:[^'\\\r\n]|\\(?:x[0-9a-fA-F]{2}|u\{[0-9a-fA-F_]+\}|.))'`)
)

func listedTests(t target, output string) (map[string]event.Location, error) {
	locs := make(map[string]event.Location)
	var tests, benchmarks int
	summary := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if summary && t.kind == "doc" && docTiming.MatchString(line) {
			continue
		}
		if summary && t.kind != "doc" {
			return nil, fmt.Errorf("unexpected output after libtest list summary: %q", line)
		}
		if m := listSummary.FindStringSubmatch(line); m != nil {
			nt, et := strconv.Atoi(m[1])
			nb, eb := strconv.Atoi(m[2])
			if et != nil || eb != nil || nt != tests || nb != benchmarks {
				return nil, fmt.Errorf("libtest list summary does not match listed tests: %q", line)
			}
			summary = true
			tests, benchmarks = 0, 0
			continue
		}
		summary = false
		i := strings.LastIndex(line, ": ")
		if i <= 0 {
			return nil, fmt.Errorf("unexpected libtest list output: %q", line)
		}
		name, kind := line[:i], line[i+2:]
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("unexpected libtest list output: %q", line)
		}
		switch kind {
		case "test":
			tests++
		case "benchmark":
			benchmarks++
		default:
			return nil, fmt.Errorf("unexpected libtest list output: %q", line)
		}
		if _, exists := locs[name]; exists {
			return nil, fmt.Errorf("duplicate libtest name %q", name)
		}
		locs[name] = event.Location{}
	}
	if !summary {
		return nil, fmt.Errorf("missing libtest list summary (custom test harnesses are not supported)")
	}
	if t.kind == "doc" {
		for name := range locs {
			locs[name] = doctestLocation(t, name)
		}
	} else if len(locs) != 0 {
		findDeclarations(t, locs)
	}
	return locs, nil
}

func doctestLocation(t target, name string) event.Location {
	m := docName.FindStringSubmatch(name)
	if m == nil {
		return event.Location{}
	}
	line, err := strconv.Atoi(m[2])
	if err != nil || line <= 0 {
		return event.Location{}
	}
	path := nativeSourcePath(t, m[1])
	if path == "" {
		return event.Location{}
	}
	return event.Location{File: path, Line: line}
}

func nativeSourcePath(t target, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	// Cargo compiles workspace-relative source paths. Older tools can report
	// package-relative paths.
	if t.workspaceRoot != "" {
		workspacePath := filepath.Join(t.workspaceRoot, path)
		if regularSourceFile(workspacePath) {
			return workspacePath
		}
		if t.packageDir != "" {
			packagePath := filepath.Join(t.packageDir, path)
			if regularSourceFile(packagePath) {
				return packagePath
			}
		}
		return workspacePath
	}
	if t.packageDir == "" {
		return ""
	}
	return filepath.Join(t.packageDir, path)
}

func regularSourceFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Follow ordinary module declarations from this target's crate root, rather
// than guessing from every Rust file in the workspace. Conditional duplicate
// declarations cannot be resolved without compiler information.
func findDeclarations(t target, locs map[string]event.Location) {
	seen := make(map[string]bool)
	decls := make(map[string]int)
	prefixes := make(map[string]bool)
	for name := range locs {
		for i := strings.LastIndex(name, "::"); i >= 0; i = strings.LastIndex(name[:i], "::") {
			prefixes[name[:i+2]] = true
		}
	}
	uncertain := make(map[string]bool)
	modules := make(map[string]bool)
	var scanFile func(path, dir, prefix string)
	var scanItems func(tokens []rustToken, path, dir, prefix string)
	scanFile = func(path, dir, prefix string) {
		if seen[path] {
			uncertain[prefix] = true
			return
		}
		data, err := os.ReadFile(path)
		if err != nil {
			uncertain[prefix] = true
			return
		}
		tokens := rustTokens(string(data))
		seen[path] = true
		scanItems(tokens, path, dir, prefix)
		delete(seen, path)
	}
	scanItems = func(tokens []rustToken, path, dir, prefix string) {
		isTest, uncertainModule := false, false
		for i := 0; i < len(tokens); {
			tok := tokens[i]
			if tok.text == "#" && i+1 < len(tokens) && tokens[i+1].text == "[" {
				end := groupEnd(tokens, i+1)
				if end < 0 {
					return
				}
				if i+3 == end && (tokens[i+2].text == "test" || tokens[i+2].text == "bench") {
					isTest = true
				}
				if end > i+2 {
					switch tokens[i+2].text {
					case "cfg", "doc", "allow", "warn", "deny", "forbid", "deprecated", "macro_use":
					default:
						uncertainModule = true
					}
				}
				i = end + 1
				continue
			}
			if tok.text == "pub" {
				i++
				if i < len(tokens) && tokens[i].text == "(" {
					end := groupEnd(tokens, i)
					if end < 0 {
						return
					}
					i = end + 1
				}
				continue
			}
			if i+2 < len(tokens) && tokens[i+1].ident {
				name := tokens[i+1].text
				switch tok.text {
				case "fn":
					if full := prefix + name; tokens[i+2].text == "(" || tokens[i+2].text == "<" {
						if _, wanted := locs[full]; wanted {
							decls[full]++
							if isTest && decls[full] == 1 && tokens[i+2].text == "(" {
								locs[full] = event.Location{File: path, Line: tok.line}
							} else {
								locs[full] = event.Location{}
							}
						}
					}
				case "mod":
					childPrefix := prefix + name + "::"
					if modules[childPrefix] {
						uncertain[childPrefix] = true
					}
					modules[childPrefix] = true
					childDir := filepath.Join(dir, name)
					switch tokens[i+2].text {
					case "{":
						end := groupEnd(tokens, i+2)
						if end < 0 {
							return
						}
						if prefixes[childPrefix] {
							if uncertainModule {
								uncertain[childPrefix] = true
							} else {
								scanItems(tokens[i+3:end], path, childDir, childPrefix)
							}
						}
						i = end
					case ";":
						if prefixes[childPrefix] {
							if child := moduleFile(dir, name); !uncertainModule && child != "" {
								scanFile(child, childDir, childPrefix)
							} else {
								uncertain[childPrefix] = true
							}
						}
						i += 2
					}
				}
			}
			if end := groupEnd(tokens, i); end >= 0 {
				i = end
			}
			i++
			isTest, uncertainModule = false, false
		}
	}
	if t.source != "" {
		scanFile(t.source, filepath.Dir(t.source), "")
	}
	for prefix := range uncertain {
		for name := range locs {
			if strings.HasPrefix(name, prefix) {
				locs[name] = event.Location{}
			}
		}
	}
}

func moduleFile(dir, name string) string {
	flat := filepath.Join(dir, name+".rs")
	nested := filepath.Join(dir, name, "mod.rs")
	a, aerr := os.Stat(flat)
	b, berr := os.Stat(nested)
	switch {
	case aerr == nil && a.Mode().IsRegular() && os.IsNotExist(berr):
		return flat
	case berr == nil && b.Mode().IsRegular() && os.IsNotExist(aerr):
		return nested
	default:
		return ""
	}
}

type rustToken struct {
	text  string
	line  int
	ident bool
}

func groupEnd(tokens []rustToken, i int) int {
	open := tokens[i].text
	var close string
	switch open {
	case "(":
		close = ")"
	case "[":
		close = "]"
	case "{":
		close = "}"
	default:
		return -1
	}
	depth := 1
	for j := i + 1; j < len(tokens); j++ {
		switch tokens[j].text {
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

// Only tokenize enough to distinguish ordinary module items from declarations
// inside comments, literals, macros, or function bodies.
func rustTokens(source string) []rustToken {
	var tokens []rustToken
	line := 1
	for source != "" {
		r, size := utf8.DecodeRuneInString(source)
		n, text, ident := size, "", false
		switch {
		case unicode.IsSpace(r):
		case strings.HasPrefix(source, "//"):
			n = strings.IndexByte(source, '\n')
			if n < 0 {
				n = len(source)
			}
		case strings.HasPrefix(source, "/*"):
			depth := 1
			for n = 2; n < len(source) && depth != 0; {
				switch {
				case strings.HasPrefix(source[n:], "/*"):
					depth++
					n += 2
				case strings.HasPrefix(source[n:], "*/"):
					depth--
					n += 2
				default:
					n++
				}
			}
			if depth != 0 {
				return nil
			}
		case rawStringStart(source) != 0:
			start := rawStringStart(source)
			end := strings.Index(source[start:], `"`+strings.Repeat("#", strings.Count(source[:start], "#")))
			if end < 0 {
				return nil
			}
			n, text = start+end+1+strings.Count(source[:start], "#"), `"literal"`
		case r == '"':
			for n = 1; n < len(source); n++ {
				if source[n] == '"' {
					break
				}
				if source[n] == '\\' {
					n++
				}
			}
			if n >= len(source) {
				return nil
			}
			n, text = n+1, `"literal"`
		case r == '\'':
			if m := rustChar.FindStringIndex(source); m != nil {
				n, text = m[1], `"literal"`
			} else {
				text = "'"
			}
		case r == '_' || unicode.IsLetter(r):
			for n < len(source) {
				next, width := utf8.DecodeRuneInString(source[n:])
				if next != '_' && !unicode.IsLetter(next) && !unicode.IsNumber(next) && !unicode.IsMark(next) {
					break
				}
				n += width
			}
			text, ident = source[:n], true
		default:
			text = source[:n]
		}
		if text != "" {
			tokens = append(tokens, rustToken{text: text, line: line, ident: ident})
		}
		line += strings.Count(source[:n], "\n")
		source = source[n:]
	}
	return tokens
}

func rawStringStart(source string) int {
	i := 0
	if source[0] == 'b' || source[0] == 'c' {
		i++
	}
	if i >= len(source) || source[i] != 'r' {
		return 0
	}
	for i++; i < len(source) && source[i] == '#'; i++ {
	}
	if i < len(source) && source[i] == '"' {
		return i + 1
	}
	return 0
}
