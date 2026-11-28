package bun

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestBunMissingSourceIdentities(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"actual/dir/keep": "",
		"missing.js":      "unrelated source",
	})
	if err := os.Symlink(filepath.Join("actual", "dir"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	canonical, err := canonicalPath(root)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path string
		rel  string
	}{
		{"link/../missing.js", "actual/missing.js"},
		{"link/../absent/deep.js", "actual/absent/deep.js"},
		{"link/../absent/../missing.js", "actual/missing.js"},
	}
	// Existing prefixes still use the filesystem's case spelling when aliases
	// are accepted, even though the final generated source cannot be opened.
	if _, err := os.Stat(filepath.Join(root, "LINK")); err == nil {
		cases = append(cases, struct{ path, rel string }{"LINK/../missing.js", "actual/missing.js"})
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			relative := filepath.FromSlash(tc.path)
			absolute := root + string(filepath.Separator) + relative
			urlPath := filepath.ToSlash(absolute)
			if !strings.HasPrefix(urlPath, "/") {
				urlPath = "/" + urlPath
			}
			fileURL := (&url.URL{Scheme: "file", Path: urlPath}).String()
			want := filepath.Join(canonical, filepath.FromSlash(tc.rel))
			for _, source := range []string{relative, absolute, fileURL, "FILE" + fileURL[4:], "FiLe" + fileURL[4:]} {
				id, file, err := fileIdentity(root, source)
				if err != nil || id != "bun:"+tc.rel || file != want {
					t.Errorf("source %q: id=%q file=%q err=%v; want %q at %q", source, id, file, err, "bun:"+tc.rel, want)
				}
			}
			for _, source := range []string{relative, absolute} {
				file, err := junitFileIdentity(root, source)
				if err != nil || file != want {
					t.Errorf("raw JUnit source %q = %q, %v; want %q", source, file, err, want)
				}
			}
		})
	}
	// A missing configured project root must preserve the same physical parent.
	id, file, err := fileIdentity(root+"/link/../absent", "source.js")
	if err != nil || id != "bun:source.js" || file != filepath.Join(canonical, "actual", "absent", "source.js") {
		t.Fatalf("missing root identity = %q at %q, %v", id, file, err)
	}
}

func TestRealBunRawJUnitFilePaths(t *testing.T) {
	requireBun(t)
	if runtime.GOOS == "windows" {
		t.Skip("colons are not legal Windows filename components")
	}
	root := t.TempDir()
	cases := []struct {
		file string
		name string
	}{
		{"file:/bad%.test.ts", "raw percent"},
		{"file:/bad%zz/case.test.ts", "raw invalid escape"},
		{"file:/encoded%20name.test.ts", "raw escaped percent"},
		{"file:/encoded name.test.ts", "raw space"},
	}
	files := map[string]string{"package.json": bunScriptPackage(t, "bun test")}
	for _, tc := range cases {
		files[tc.file] = "import {test} from 'bun:test'; test(" + strconv.Quote(tc.name) + ", () => {});\n"
	}
	writeBunFiles(t, root, files)
	canonical, err := canonicalPath(root)
	if err != nil {
		t.Fatal(err)
	}
	a, session := New(), engine.New()
	if err := a.Discover(runContext(t), root, session.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(runContext(t), root, adapter.Selection{}, session.Apply); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		node := named(t, session, tc.name)
		want := filepath.Join(canonical, filepath.FromSlash(tc.file))
		if node.Status != event.StatusPass {
			t.Fatalf("raw filename %q result = %+v", tc.file, node)
		}
		if loc, ok := a.Locate(node.ID); !ok || loc.File != want || loc.Line != 1 {
			t.Fatalf("raw filename %q Locate = %+v, %v; want %q:1", tc.file, loc, ok, want)
		}
	}
	if diagnostic := session.Get(runtimeID); diagnostic != nil {
		t.Fatalf("successful raw filenames produced a runtime diagnostic: %+v", diagnostic)
	}
	selected := named(t, session, "raw percent").ID
	var started []string
	if err := a.Run(runContext(t), root, adapter.Selection{NodeIDs: []string{selected}}, func(e event.Event) {
		session.Apply(e)
		if e.Type == event.TypeNodeStarted {
			started = append(started, e.NodeID)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(started) != 1 || started[0] != selected || session.Get(selected).Status != event.StatusPass {
		t.Fatalf("raw filename selected rerun started %v; want only %q passing", started, selected)
	}
}

func TestRealBunLocalhostAndMissingSourceLocations(t *testing.T) {
	requireBun(t)
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json":           bunScriptPackage(t, "bun test"),
		"actual/dir/keep":        "",
		"actual/local.js":        "mapped source",
		"actual/local space%.js": "mapped source",
		"missing.js":             "unrelated source",
	})
	if err := os.Symlink(filepath.Join("actual", "dir"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	canonical, err := canonicalPath(root)
	if err != nil {
		t.Fatal(err)
	}
	urlRoot := filepath.ToSlash(root)
	if !strings.HasPrefix(urlRoot, "/") {
		urlRoot = "/" + urlRoot
	}
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{
			name:   "uppercase local authority",
			source: (&url.URL{Scheme: "file", Host: "LOCALHOST", Path: urlRoot + "/actual/local.js"}).String(),
			want:   filepath.Join(canonical, "actual", "local.js"),
		},
		{
			name:   "uppercase file scheme",
			source: (&url.URL{Scheme: "FILE", Host: "LOCALHOST", Path: urlRoot + "/actual/local.js"}).String(),
			want:   filepath.Join(canonical, "actual", "local.js"),
		},
		{
			name:   "mixed file scheme and encoded path",
			source: (&url.URL{Scheme: "FiLe", Path: urlRoot + "/actual/local space%.js"}).String(),
			want:   filepath.Join(canonical, "actual", "local space%.js"),
		},
		{
			name:   "missing mapped leaf",
			source: filepath.ToSlash(root) + "/link/../missing.js",
			want:   filepath.Join(canonical, "actual", "missing.js"),
		},
	}
	entry := "import {test} from 'bun:test';\nglobalThis.__pathTest = test;\n"
	for _, tc := range cases {
		code := "\nglobalThis.__pathTest(" + strconv.Quote(tc.name) + ", () => { throw new Error('mapped failure'); });\n//# sourceURL=" + tc.source
		entry += "eval(" + strconv.Quote(code) + ");\n"
	}
	writeBunFiles(t, root, map[string]string{"entry.test.js": entry})
	a, session := New(), engine.New()
	if err := a.Discover(runContext(t), root, session.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(runContext(t), root, adapter.Selection{}, session.Apply); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		node := named(t, session, tc.name)
		if node.Status != event.StatusFail || node.Location == nil || node.Location.File != tc.want {
			t.Fatalf("%s result = %+v; want failed at %q", tc.name, node, tc.want)
		}
		if loc, ok := a.Locate(node.ID); !ok || loc.File != tc.want || loc.Line != 2 {
			t.Fatalf("%s Locate = %+v, %v; want %q:2", tc.name, loc, ok, tc.want)
		}
		if node.Failure == nil || len(node.Failure.Frames) == 0 || node.Failure.Frames[0].File != tc.want {
			t.Fatalf("%s failure = %+v; want frame at %q", tc.name, node.Failure, tc.want)
		}
	}
	if diagnostic := session.Get(runtimeID); diagnostic != nil {
		t.Fatalf("ordinary mapped failures produced a runtime diagnostic: %+v", diagnostic)
	}
}

func TestParserMixedCaseFileURLBoundaries(t *testing.T) {
	for _, tc := range []struct {
		source, want string
		wantErr      bool
	}{
		{source: "FILE://LOCALHOST/PROJECT/mapped%20file.ts", want: "/PROJECT/mapped file.ts"},
		{source: "FiLe:///PROJECT/mapped%25file.ts", want: "/PROJECT/mapped%file.ts"},
		{source: "FiLe://example.invalid/PROJECT/remote.ts"},
		{source: "FiLe:generated.ts", want: "/PROJECT/FiLe:generated.ts"},
		{source: "FiLe:///PROJECT/bad%zz.ts", wantErr: true},
		{source: "FILE:", wantErr: true},
	} {
		t.Run(tc.source, func(t *testing.T) {
			p := newRunParser("/PROJECT", func(event.Event) {})
			failure, err := p.errorDetail([]byte(`{"message":"mapped failure","urls":["` + tc.source + `"],"lineColumns":[4,8]}`))
			if tc.wantErr {
				if err == nil {
					t.Fatal("malformed local URL metadata was silently accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if failure.Message != "mapped failure" {
				t.Fatalf("source metadata changed failure detail: %+v", failure)
			}
			if tc.want == "" {
				if len(failure.Frames) != 0 {
					t.Fatalf("remote source supplied a local navigation target: %+v", failure.Frames)
				}
			} else if len(failure.Frames) != 1 || failure.Frames[0] != (event.Frame{File: tc.want, Line: 4, Col: 8}) {
				t.Fatalf("mapped failure frame = %+v; want %q:4:8", failure.Frames, tc.want)
			}
		})
	}
}
