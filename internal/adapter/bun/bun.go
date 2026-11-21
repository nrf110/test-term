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
	runtimeTestFileRe = regexp.MustCompile("(?i)" + testFilePattern)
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
		if json.Unmarshal(value, &command) == nil && command != "" {
			commands[key.(string)] = command
		}
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	*scripts = commands
	return nil
}

// Normalize Bun's manifest extensions only after strict decoding fails. Compact
// into the owned buffer until an expanded escape or number needs separate output.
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
	for i := 0; i < len(contents); {
		if c := contents[i]; c == '-' || c == '.' || c >= '0' && c <= '9' {
			number, width := normalizeBunPackageNumber(contents[i:])
			if width == 0 {
				return nil
			}
			if len(number) > width {
				grow()
			}
			out = append(out, number...)
			i += width
			comma = -1
			continue
		}
		switch contents[i] {
		case '"', '\'':
			quote := contents[i]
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
			comma = -1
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
		case ',':
			comma = len(out)
		case '}', ']':
			if comma >= 0 {
				out[comma] = ' '
			}
			comma = -1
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
		}
		out = append(out, contents[i])
		i++
	}
	return out
}

// Preserve numeric values while converting native literal spellings to JSON.
// Ordinary JSON numbers borrow their original bytes without an allocation.
func normalizeBunPackageNumber(source []byte) ([]byte, int) {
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
			if end <= i || !bunPackageNumberEnd(source, end) {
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
	if !bunPackageNumberEnd(source, i) {
		return nil, 0
	}
	leadingZero := integerEnd-start > 1 && source[start] == '0'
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

func bunPackageNumberEnd(source []byte, end int) bool {
	if end == len(source) {
		return true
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
		_, err = toml.DecodeFile(path, &document)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, fmt.Errorf("read Bun test configuration: %w", err)
	}
	if table, ok := document["test"]; ok {
		fields, ok := table.(map[string]any)
		if !ok {
			return config, errors.New("read Bun test configuration: test must be a table")
		}
		config.Test = &bunTestConfig{}
		if value, ok := fields["root"]; ok {
			value, ok := value.(string)
			if !ok {
				return config, errors.New("read Bun test configuration: test.root must be a string")
			}
			config.Test.Root = value
		}
	}
	return config, nil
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
		// Runtime-only aliases follow Bun's case-insensitive filename
		// matching; the inexpensive static discovery boundary is unchanged.
		filePattern = runtimeTestFileRe
	}
	if !info.IsDir() {
		if !filePattern.MatchString(filepath.Base(root)) {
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
			return err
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
					return err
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
	if err == fs.SkipAll {
		return nil
	}
	return err
}

// Bun reports canonical entrypoints, even for file symlinks. Validate cached
// runnable aliases before use, and recover missing test-suffixed aliases lazily.
// Ordinary selections never require another filesystem walk.
func (a *Adapter) resolveEntrypoints(ctx context.Context, root string, files []string) error {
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
		if !testFileRe.MatchString(filepath.Base(file)) {
			if missing == nil {
				missing = make(map[string]bool)
			}
			missing[file] = true
		}
	}
	if len(missing) == 0 {
		return nil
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
		if err != nil {
			return err
		}
		if len(missing) == 0 {
			break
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
