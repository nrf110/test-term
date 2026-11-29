package jest

import (
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/nrf110/test-term/internal/event"
)

const idPrefix = "jest:"

// The file path alone cannot identify a Jest node: several projects may run it.
// The tuple also keeps suite hierarchy, test titles and node kinds distinct.
type nodeID struct {
	Project    string     `json:"p"`
	File       string     `json:"f,omitempty"`
	Suites     []string   `json:"s,omitempty"`
	Test       string     `json:"t,omitempty"`
	Kind       event.Kind `json:"k"`
	Occurrence int        `json:"o,omitempty"`
}

func encodeNodeID(n nodeID) string {
	data, _ := json.Marshal(n)
	return idPrefix + base64.RawURLEncoding.EncodeToString(data)
}

func projectNodeID(projectID string) string {
	return encodeNodeID(nodeID{Project: projectID, Kind: event.KindSuite})
}

func fileNodeID(projectID, absPath string) string {
	return encodeNodeID(nodeID{Project: projectID, File: filepath.Clean(absPath), Kind: event.KindFile})
}

func suiteNodeID(projectID, absPath string, ancestors []string) string {
	return encodeNodeID(nodeID{Project: projectID, File: filepath.Clean(absPath), Suites: ancestors, Kind: event.KindSuite})
}

func testNodeID(projectID, absPath string, ancestors []string, title string) string {
	return testOccurrenceNodeID(projectID, absPath, ancestors, title, 0)
}

func testOccurrenceNodeID(projectID, absPath string, ancestors []string, title string, occurrence int) string {
	return encodeNodeID(nodeID{Project: projectID, File: filepath.Clean(absPath), Suites: ancestors, Test: title, Kind: event.KindTest, Occurrence: occurrence})
}

func splitNodeID(id string) (nodeID, bool) {
	var n nodeID
	encoded, ok := strings.CutPrefix(id, idPrefix)
	if !ok {
		return n, false
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(data, &n) != nil || n.Project == "" {
		return nodeID{}, false
	}
	switch n.Kind {
	case event.KindFile:
		ok = n.File != "" && len(n.Suites) == 0 && n.Test == "" && n.Occurrence == 0
	case event.KindSuite:
		ok = (n.File == "") == (len(n.Suites) == 0) && n.Test == "" && n.Occurrence == 0
	case event.KindTest:
		ok = n.File != "" && n.Occurrence >= 0
	default:
		ok = false
	}
	return n, ok
}
