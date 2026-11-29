package jest

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nrf110/test-term/internal/event"
)

func TestJestIDsRoundTrip(t *testing.T) {
	p := "workspace::project [1]/α"
	f := filepath.Join(t.TempDir(), "file::[name] #.test.js")
	suites := []string{"A::B", "nested [α]", ""}
	title := "title::with a\nnewline and 🧪"
	tests := []struct {
		id   string
		want nodeID
	}{
		{projectNodeID(p), nodeID{Project: p, Kind: event.KindSuite}},
		{fileNodeID(p, f), nodeID{Project: p, File: f, Kind: event.KindFile}},
		{suiteNodeID(p, f, suites), nodeID{Project: p, File: f, Kind: event.KindSuite, Suites: suites}},
		{testNodeID(p, f, suites, title), nodeID{Project: p, File: f, Kind: event.KindTest, Suites: suites, Test: title}},
		{testOccurrenceNodeID(p, f, suites, title, 2), nodeID{Project: p, File: f, Kind: event.KindTest, Suites: suites, Test: title, Occurrence: 2}},
		{testNodeID(p, f, nil, ""), nodeID{Project: p, File: f, Kind: event.KindTest}},
	}
	for _, tt := range tests {
		got, ok := splitNodeID(tt.id)
		if !ok || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("splitNodeID(%q) = %+v, %v; want %+v", tt.id, got, ok, tt.want)
		}
	}
}

func TestJestIDsKeepHierarchyAndProjectsDistinct(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sample.js")
	ids := []string{
		fileNodeID("project-a", file),
		fileNodeID("project-b", file),
		suiteNodeID("project-a", file, []string{"a::b"}),
		suiteNodeID("project-a", file, []string{"a", "b"}),
		testNodeID("project-a", file, []string{"a"}, "b"),
		testOccurrenceNodeID("project-a", file, []string{"a"}, "b", 1),
		testNodeID("project-a", file, nil, "a::b"),
		testNodeID("project-a", file, []string{"a::b"}, ""),
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("duplicate ID: %q", id)
		}
		seen[id] = true
	}
}

func TestSplitJestIDRejectsMalformedIDs(t *testing.T) {
	for _, id := range []string{
		"", "go:foo", "jest:", "jest:a!b", "jest:e30",
		encodeNodeID(nodeID{Kind: event.KindFile}),
		encodeNodeID(nodeID{Project: "p", Kind: event.KindTest}),
		encodeNodeID(nodeID{Project: "p", Kind: event.KindSuite, Suites: []string{"s"}}),
		encodeNodeID(nodeID{Project: "p", File: "test.js", Kind: event.KindFile, Occurrence: 1}),
		encodeNodeID(nodeID{Project: "p", File: "test.js", Kind: event.KindSuite, Suites: []string{"s"}, Occurrence: 1}),
		encodeNodeID(nodeID{Project: "p", File: "test.js", Kind: event.KindTest, Occurrence: -1}),
	} {
		if _, ok := splitNodeID(id); ok {
			t.Errorf("accepted malformed ID %q", id)
		}
	}
}
