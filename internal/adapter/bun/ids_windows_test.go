package bun

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/event"
)

func TestWindowsJUnitReconcilesNativePaths(t *testing.T) {
	root, err := canonicalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, attr := range []string{`nested\case.test.ts`, "nested/case.test.ts"} {
		t.Run(attr, func(t *testing.T) {
			writeBunFiles(t, root, map[string]string{"nested/case.test.ts": ""})
			file := filepath.Join(root, "nested", "case.test.ts")
			var recorder parserRecorder
			p := newRunParser(root, recorder.emit)
			enterFile(t, p, file)
			source, err := json.Marshal(file)
			if err != nil {
				t.Fatal(err)
			}
			feed(t, p, time.Time{}, `{"method":"TestReporter.found","params":{"id":1,"url":`+string(source)+`,"line":2,"name":"native","type":"test"}}`)
			report := `<testsuites><testsuite file="` + attr + `"><testcase name="native" line="2"/></testsuite></testsuites>`
			if err := p.reconcile([]byte(report)); err != nil {
				t.Fatal(err)
			}
			id := "bun:nested/case.test.ts::test:native@2#1"
			result := recorder.last(t, event.TypeNodeFinished, id)
			if result.Status != event.StatusPass || p.unresolved() || p.hadDiagnostic {
				t.Fatalf("native Windows report did not reconcile: %+v", result)
			}
		})
	}
}

func TestWindowsRootRelativeSourceIdentityAndNavigation(t *testing.T) {
	base, err := canonicalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "project")
	mapped := filepath.Join(base, "src", "mapped.ts")
	rootRelative := mapped[len(filepath.VolumeName(mapped)):]
	collisionRelative := strings.TrimLeft(rootRelative, `\/`)
	writeBunFiles(t, base, map[string]string{"src/mapped.ts": "mapped source"})
	writeBunFiles(t, root, map[string]string{
		"src/mapped.ts":   "project-relative source",
		collisionRelative: "unrelated same-spelling source",
	})
	cases := []struct {
		name, source, id, file string
	}{
		{"root-relative backslashes", rootRelative, "bun:../src/mapped.ts", mapped},
		{"root-relative slashes", filepath.ToSlash(rootRelative), "bun:../src/mapped.ts", mapped},
		{"absolute path", mapped, "bun:../src/mapped.ts", mapped},
		{"project-relative path", `src\mapped.ts`, "bun:src/mapped.ts", filepath.Join(root, "src", "mapped.ts")},
		{"project-relative collision", collisionRelative, "bun:" + fileIDEscapes.Replace(filepath.ToSlash(collisionRelative)), filepath.Join(root, collisionRelative)},
	}
	if volume := filepath.VolumeName(mapped); len(volume) == 2 && volume[1] == ':' {
		cases = append(cases, struct{ name, source, id, file string }{
			"drive-qualified file URL", (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(mapped)}).String(), "bun:../src/mapped.ts", mapped,
		})
	}
	p := newRunParser(root, func(event.Event) {})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, file, err := fileIdentity(root, tc.source)
			if err != nil || id != tc.id || file != tc.file {
				t.Fatalf("source %q identity = %q at %q, %v; want %q at %q", tc.source, id, file, err, tc.id, tc.file)
			}
			data, err := json.Marshal(struct {
				Message     string   `json:"message"`
				URLs        []string `json:"urls"`
				LineColumns []int    `json:"lineColumns"`
			}{"mapped failure", []string{tc.source}, []int{4, 8}})
			if err != nil {
				t.Fatal(err)
			}
			failure, err := p.errorDetail(data)
			if err != nil {
				t.Fatal(err)
			}
			if len(failure.Frames) != 1 || failure.Frames[0] != (event.Frame{File: tc.file, Line: 4, Col: 8}) {
				t.Fatalf("source %q navigation = %+v; want %q:4:8", tc.source, failure.Frames, tc.file)
			}
		})
	}
}

func TestWindowsCrossVolumeSourceIdentityAndNavigation(t *testing.T) {
	base := t.TempDir()
	writeBunFiles(t, base, map[string]string{"mapped %.test.ts": ""})
	mapped, err := canonicalPath(filepath.Join(base, "mapped %.test.ts"))
	if err != nil {
		t.Fatal(err)
	}
	// A synthetic project volume avoids requiring two mounted drives in CI.
	root := `C:\`
	volume := filepath.VolumeName(mapped)
	if strings.EqualFold(volume, "C:") {
		root = `D:\`
	}
	slashPath := filepath.ToSlash(mapped)
	urlPath := slashPath
	if !strings.HasPrefix(urlPath, "/") {
		urlPath = "/" + urlPath
	}
	fileURL := (&url.URL{Scheme: "file", Path: urlPath}).String()
	wantID := "bun:" + strings.NewReplacer("%", "%25", ":", "%3A").Replace(slashPath)
	aliases := []string{mapped, slashPath, fileURL}
	if len(volume) == 2 && volume[1] == ':' {
		aliases = append(aliases, strings.ToLower(volume)+mapped[len(volume):])
	}
	for _, source := range aliases {
		id, abs, err := fileIdentity(root, source)
		if err != nil || id != wantID || abs != mapped || fileDisplayName(id) != slashPath {
			t.Fatalf("source %q identity = %q at %q (display %q), %v; want %q at %q", source, id, abs, fileDisplayName(id), err, wantID, mapped)
		}
	}
	if file, err := junitFileIdentity(root, mapped); err != nil || file != mapped {
		t.Fatalf("JUnit file = %q, %v; want %q", file, err, mapped)
	}

	var recorder parserRecorder
	p := newRunParser(root, recorder.emit)
	if err := p.beginFile(mapped); err != nil {
		t.Fatal(err)
	}
	source, err := json.Marshal(fileURL)
	if err != nil {
		t.Fatal(err)
	}
	feed(t, p, time.Time{},
		`{"method":"TestReporter.found","params":{"id":1,"url":`+string(source)+`,"line":2,"name":"external","type":"test"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"LifecycleReporter.error","params":{"message":"mapped failure","urls":[`+string(source)+`],"lineColumns":[4,8]}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"fail","elapsed":0}}`,
	)
	file := recorder.last(t, event.TypeNodeDiscovered, wantID)
	if file.Name != slashPath || file.Location == nil || file.Location.File != mapped {
		t.Fatalf("cross-volume file event = %+v", file)
	}
	childID := wantID + "::test:external@2#1"
	child := recorder.last(t, event.TypeNodeDiscovered, childID)
	if child.ParentID != wantID || child.Location == nil || *child.Location != (event.Location{File: mapped, Line: 2}) {
		t.Fatalf("cross-volume test event = %+v", child)
	}
	result := recorder.last(t, event.TypeNodeFinished, childID)
	if result.Status != event.StatusFail || result.Failure == nil || len(result.Failure.Frames) != 1 || result.Failure.Frames[0] != (event.Frame{File: mapped, Line: 4, Col: 8}) || p.hadDiagnostic {
		t.Fatalf("cross-volume result = %+v, diagnostic=%v", result, p.hadDiagnostic)
	}
	if loc := p.locs[childID]; loc != (event.Location{File: mapped, Line: 4, Col: 8}) {
		t.Fatalf("cross-volume failure navigation = %+v", loc)
	}
}

func TestWindowsMissingCrossVolumeSourceIdentity(t *testing.T) {
	root, err := canonicalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	volume := "C:"
	if strings.EqualFold(filepath.VolumeName(root), volume) {
		volume = "D:"
	}
	relative := filepath.Base(filepath.Dir(root)) + "/" + filepath.Base(root) + `/missing %.ts`
	path := volume + `\` + filepath.FromSlash(relative)
	wantID := "bun:" + volume[:1] + "%3A/" + strings.ReplaceAll(relative, "%", "%25")
	for _, source := range []string{path, filepath.ToSlash(path), strings.ToLower(volume) + path[len(volume):]} {
		id, abs, err := fileIdentity(root, source)
		if err != nil || id != wantID || abs != path {
			t.Fatalf("generated source %q identity = %q at %q, %v; want %q at %q", source, id, abs, err, wantID, path)
		}
	}
	// A legal project-relative path resembling the escaped volume must retain
	// its literal percent sign rather than colliding with the external file.
	id, _, err := fileIdentity(root, volume[:1]+"%3A/"+relative)
	if want := "bun:" + volume[:1] + "%253A/" + strings.ReplaceAll(relative, "%", "%25"); err != nil || id != want || id == wantID {
		t.Fatalf("project-relative identity = %q, %v; want %q distinct from %q", id, err, want, wantID)
	}
}

func TestWindowsRootRelativeJoinPreservesNativeVolumesAndParents(t *testing.T) {
	for _, tc := range []struct{ root, source, want string }{
		{`C:\project`, `\src\mapped.ts`, `C:\src\mapped.ts`},
		{`C:\project`, `/src/mapped.ts`, `C:/src/mapped.ts`},
		{`C:\project`, `src\mapped.ts`, `C:\project\src\mapped.ts`},
		{`C:\project`, `\link\..\mapped.ts`, `C:\link\..\mapped.ts`},
		{`C:\project`, `D:\link\..\mapped.ts`, `D:\link\..\mapped.ts`},
		{`C:\project`, `\\server\share\link\..\mapped.ts`, `\\server\share\link\..\mapped.ts`},
		{`\\server\share\project`, `\link\..\mapped.ts`, `\\server\share\link\..\mapped.ts`},
	} {
		if got := joinPath(tc.root, tc.source); got != tc.want {
			t.Errorf("joinPath(%q, %q) = %q; want %q", tc.root, tc.source, got, tc.want)
		}
	}
}
