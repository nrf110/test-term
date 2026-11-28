package bun

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/event"
)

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
