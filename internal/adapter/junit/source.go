package junit

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

type sourceToken struct {
	text string
	line int
}
type sourceFile struct {
	path, pkg string
	tokens    []sourceToken
	lines     int
}
type sourceIndex struct{ files []sourceFile }

var jvmToken = regexp.MustCompile("(?s)//[^\\n]*|/\\*.*?\\*/|\"\"\".*?\"\"\"|\"(?:\\\\.|[^\"\\\\])*\"|'(?:\\\\.|[^'\\\\])*'|`[^`\\n]+`|[\\pL_$][\\pL\\pN_$]*|[^\\s]")
var jvmFrame = regexp.MustCompile(`(?m)^[ \t]*at (?:[^\s/]+/)*/*([^\s/(]+)\(([^():]+\.(?:java|kt)):(\d+)\)`)

func readSource(path string) (sourceFile, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return sourceFile{}, false
	}
	file := sourceFile{path: path, lines: 1 + strings.Count(string(data), "\n")}
	line, prev := 1, 0
	for _, span := range jvmToken.FindAllIndex(data, -1) {
		line += strings.Count(string(data[prev:span[0]]), "\n")
		text := string(data[span[0]:span[1]])
		if !strings.HasPrefix(text, "//") && !strings.HasPrefix(text, "/*") {
			file.tokens = append(file.tokens, sourceToken{text, line})
		}
		line += strings.Count(text, "\n")
		prev = span[1]
	}
	for i, t := range file.tokens {
		if t.text != "package" {
			continue
		}
		var parts []string
		for j := i + 1; j < len(file.tokens); j++ {
			token := file.tokens[j]
			if token.line != t.line || token.text == ";" {
				break
			}
			if len(parts) > 0 && token.text != "." && parts[len(parts)-1] != "." {
				break
			}
			parts = append(parts, strings.Trim(token.text, "`"))
		}
		file.pkg = strings.Join(parts, "")
		break
	}
	return file, true
}

func indexSources(root string) *sourceIndex {
	index := &sourceIndex{}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "build" || d.Name() == "target" || d.Name() == "node_modules" || exists(path, "pom.xml") || exists(path, "build.gradle") || exists(path, "build.gradle.kts")) {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(path); ext != ".java" && ext != ".kt" {
			return nil
		}
		if file, ok := readSource(path); ok {
			index.files = append(index.files, file)
		}
		return nil
	})
	return index
}

func splitClass(class string) (string, string) {
	class, _, _ = strings.Cut(class, "$")
	i := strings.LastIndexByte(class, '.')
	if i < 0 {
		return "", class
	}
	return class[:i], class[i+1:]
}

func (f sourceFile) classLine(name string) int {
	for i, t := range f.tokens {
		if i > 0 && strings.Trim(t.text, "`") == name {
			switch f.tokens[i-1].text {
			case "class", "interface", "object", "record", "enum":
				return t.line
			}
		}
	}
	return 0
}

func (s *sourceIndex) classFile(class string) (*sourceFile, int) {
	pkg, name := splitClass(class)
	var found *sourceFile
	var line int
	for i := range s.files {
		file := &s.files[i]
		if file.pkg != pkg {
			continue
		}
		n := file.classLine(name)
		if n == 0 {
			continue
		}
		if found != nil {
			return nil, 0
		}
		found, line = file, n
	}
	return found, line
}

func methodName(name string) string {
	name, _, _ = strings.Cut(name, "(")
	name, _, _ = strings.Cut(name, "[")
	return strings.TrimSpace(name)
}

func (f sourceFile) methodLine(name string) int {
	name = methodName(name)
	if name == "" {
		return 0
	}
	var line int
	for i, t := range f.tokens {
		if strings.Trim(t.text, "`") != name || i == 0 || i+1 >= len(f.tokens) || f.tokens[i+1].text != "(" {
			continue
		}
		prev := f.tokens[i-1].text
		if prev == "." || prev == "new" || prev == "return" || prev == "=" || prev == "{" || prev == ";" {
			continue
		}
		depth := 1
		j := i + 2
		for ; j < len(f.tokens) && depth > 0; j++ {
			switch f.tokens[j].text {
			case "(":
				depth++
			case ")":
				depth--
			}
		}
		if j >= len(f.tokens) {
			continue
		}
		switch f.tokens[j].text {
		case "{", "throws", ":", "=":
		default:
			continue
		}
		if line != 0 {
			return 0
		}
		line = t.line
	}
	return line
}

func (f sourceFile) titleLine(title string) int {
	var line int
	for _, t := range f.tokens {
		if len(t.text) < 2 || t.text[0] != '"' {
			continue
		}
		value, err := strconv.Unquote(t.text)
		if err != nil || value != title {
			continue
		}
		if line != 0 {
			return 0
		}
		line = t.line
	}
	return line
}

func (s *sourceIndex) location(n node, kind event.Kind, method, name string) *event.Location {
	file, line := s.classFile(n.ClassName)
	if file == nil {
		return nil
	}
	if kind == event.KindTest || len(n.Path) > 1 {
		specific := file.methodLine(method)
		if specific == 0 {
			specific = file.methodLine(name)
		}
		if specific == 0 {
			specific = file.titleLine(name)
		}
		if specific != 0 {
			line = specific
		}
	}
	return &event.Location{File: file.path, Line: line}
}

func (s *sourceIndex) frames(text string) []event.Frame {
	var frames []event.Frame
	for _, m := range jvmFrame.FindAllStringSubmatch(text, -1) {
		i := strings.LastIndexByte(m[1], '.')
		if i < 0 {
			continue
		}
		class := m[1][:i]
		pkg, _ := splitClass(class)
		line, err := strconv.Atoi(m[3])
		if err != nil || line <= 0 {
			continue
		}
		var path string
		for _, f := range s.files {
			if f.pkg == pkg && filepath.Base(f.path) == m[2] && line <= f.lines {
				if path != "" {
					path = ""
					break
				}
				path = f.path
			}
		}
		if path != "" {
			frames = append(frames, event.Frame{Function: m[1], File: path, Line: line})
		}
	}
	return frames
}

type sourceResolver struct {
	root    string
	scopes  map[string]string
	indexes map[string]*sourceIndex
	methods map[string]string
	adapter *Adapter
}

func newSourceResolver(root string, a *Adapter) *sourceResolver {
	return &sourceResolver{root: root, scopes: map[string]string{}, indexes: map[string]*sourceIndex{}, methods: map[string]string{}, adapter: a}
}

func (s *sourceResolver) index(task string) *sourceIndex {
	scope := s.scopes[task]
	if scope == "" {
		scope = s.root
		if strings.HasPrefix(task, ":") {
			parts := strings.Split(strings.TrimPrefix(task, ":"), ":")
			scope = filepath.Join(append([]string{scope}, parts[:len(parts)-1]...)...)
		}
	}
	if index := s.indexes[scope]; index != nil {
		return index
	}
	index := indexSources(scope)
	s.indexes[scope] = index
	return index
}

func (s *sourceResolver) emit(next adapter.Emit) adapter.Emit {
	return func(e event.Event) {
		if e.Type != event.TypeNodeDiscovered && (e.Type != event.TypeNodeFinished || e.Failure == nil) {
			next(e)
			return
		}
		var n node
		if !strings.HasPrefix(e.NodeID, prefix) || json.Unmarshal([]byte(strings.TrimPrefix(e.NodeID, prefix)), &n) != nil || n.ClassName == "" {
			next(e)
			return
		}
		index := s.index(n.Task)
		if e.Type == event.TypeNodeDiscovered {
			e.Location = index.location(n, e.NodeKind, s.methods[e.NodeID], e.Name)
			s.adapter.mu.Lock()
			if e.Location != nil {
				s.adapter.locs[e.NodeID] = *e.Location
			} else if _, ok := s.adapter.locs[e.NodeID]; ok {
				delete(s.adapter.locs, e.NodeID)
				e.Location = &event.Location{}
			}
			s.adapter.mu.Unlock()
		} else {
			e.Failure.Frames = index.frames(e.Failure.Message)
		}
		next(e)
	}
}
